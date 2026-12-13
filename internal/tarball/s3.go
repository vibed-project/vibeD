package tarball

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/vibed-project/vibeD/internal/config"
)

// s3Scheme prefixes the durable reference the s3 backend persists.
const s3Scheme = "s3://"

// s3Store streams tarballs to an S3-compatible bucket (AWS S3 or any S3-compatible store).
// Put returns a stable s3://<bucket>/<key> reference; FetchURL mints a fresh
// pre-signed GET URL from it each time the source is handed out, so the
// agent fetches straight from object storage (not through vibeD) and no
// expiring credential is ever persisted.
type s3Store struct {
	client     s3ObjectAPI
	presign    s3Presigner
	bucket     string
	presignTTL time.Duration
}

// s3ObjectAPI is the subset of *s3.Client the store uses (fakeable in tests).
type s3ObjectAPI interface {
	PutObject(ctx context.Context, in *s3.PutObjectInput, optFns ...func(*s3.Options)) (*s3.PutObjectOutput, error)
	DeleteObject(ctx context.Context, in *s3.DeleteObjectInput, optFns ...func(*s3.Options)) (*s3.DeleteObjectOutput, error)
}

// s3Presigner is the subset of *s3.PresignClient the store uses.
type s3Presigner interface {
	PresignGetObject(ctx context.Context, in *s3.GetObjectInput, optFns ...func(*s3.PresignOptions)) (*v4.PresignedHTTPRequest, error)
}

// loadAWSConfig resolves credentials through the standard AWS SDK chain
// (AWS_* env vars, shared config/credentials files, web identity / IRSA,
// ECS and EC2 instance roles). Static accessKey/secretKey from the vibeD
// config, when set, take precedence over the chain.
func loadAWSConfig(ctx context.Context, cfg config.S3TarballConfig) (aws.Config, error) {
	opts := []func(*awsconfig.LoadOptions) error{}
	if cfg.Region != "" {
		opts = append(opts, awsconfig.WithRegion(cfg.Region))
	}
	if cfg.AccessKey != "" {
		opts = append(opts, awsconfig.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider(cfg.AccessKey, cfg.SecretKey, "")))
	}
	// Only send and verify checksums where the S3 API requires them. Since
	// s3 v1.73 the SDK adds CRC32 checksum headers or aws-chunked trailers to
	// every upload by default, which many S3-compatible services (Ceph RGW,
	// GCS, Backblaze B2, Garage) reject.
	opts = append(opts,
		awsconfig.WithRequestChecksumCalculation(aws.RequestChecksumCalculationWhenRequired),
		awsconfig.WithResponseChecksumValidation(aws.ResponseChecksumValidationWhenRequired),
	)
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return aws.Config{}, fmt.Errorf("tarball s3: load AWS config: %w", err)
	}
	// SigV4 always signs for a region. S3-compatible services accept
	// us-east-1 (R2 also takes "auto"), and so does AWS's global endpoint.
	if awsCfg.Region == "" {
		awsCfg.Region = "us-east-1"
	}
	return awsCfg, nil
}

func newS3Store(cfg config.S3TarballConfig) (*s3Store, error) {
	if cfg.Bucket == "" {
		return nil, fmt.Errorf("tarball s3: storage.tarball.s3.bucket is required")
	}
	ttl := 15 * time.Minute
	if cfg.PresignTTL != "" {
		d, err := time.ParseDuration(cfg.PresignTTL)
		if err != nil {
			return nil, fmt.Errorf("tarball s3: invalid presignTTL %q: %w", cfg.PresignTTL, err)
		}
		ttl = d
	}

	awsCfg, err := loadAWSConfig(context.Background(), cfg)
	if err != nil {
		return nil, err
	}

	client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		if cfg.Endpoint != "" {
			o.BaseEndpoint = aws.String(cfg.Endpoint)
		}
		o.UsePathStyle = usePathStyle(cfg)
	})

	return &s3Store{
		client:     client,
		presign:    s3.NewPresignClient(client),
		bucket:     cfg.Bucket,
		presignTTL: ttl,
	}, nil
}

// usePathStyle: the configured value, else path-style for any custom
// endpoint and virtual-hosted for AWS.
func usePathStyle(cfg config.S3TarballConfig) bool {
	if cfg.UsePathStyle != nil {
		return *cfg.UsePathStyle
	}
	return cfg.Endpoint != ""
}

func (s *s3Store) Put(ctx context.Context, id string, r io.Reader) (string, error) {
	if id == "" {
		return "", fmt.Errorf("tarball s3: id is empty")
	}
	// Upload a seekable body with a known length: the SDK then signs the
	// payload hash in a plain PUT. An unseekable stream would need
	// aws-chunked encoding, which S3-compatible services often don't speak
	// (and which the SDK refuses over plain HTTP).
	body, size, cleanup, err := seekableBody(r)
	if err != nil {
		return "", fmt.Errorf("tarball s3: buffer source: %w", err)
	}
	defer cleanup()
	key := objectName(id)
	if _, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        aws.String(s.bucket),
		Key:           aws.String(key),
		Body:          body,
		ContentLength: aws.Int64(size),
		ContentType:   aws.String("application/gzip"),
	}); err != nil {
		return "", fmt.Errorf("tarball s3: put %s: %w", key, err)
	}

	return s3Scheme + s.bucket + "/" + key, nil
}

// seekableBody returns r as an io.ReadSeeker positioned at its start, with
// the number of bytes left to read. A reader that can't seek is spooled to a
// temp file first; cleanup removes it.
func seekableBody(r io.Reader) (io.ReadSeeker, int64, func(), error) {
	noop := func() {}
	if rs, ok := r.(io.ReadSeeker); ok {
		cur, err := rs.Seek(0, io.SeekCurrent)
		if err != nil {
			return nil, 0, noop, err
		}
		end, err := rs.Seek(0, io.SeekEnd)
		if err != nil {
			return nil, 0, noop, err
		}
		if _, err := rs.Seek(cur, io.SeekStart); err != nil {
			return nil, 0, noop, err
		}
		return rs, end - cur, noop, nil
	}
	f, err := os.CreateTemp("", "vibed-s3-put-*")
	if err != nil {
		return nil, 0, noop, err
	}
	cleanup := func() { _ = f.Close(); _ = os.Remove(f.Name()) }
	n, err := io.Copy(f, r)
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		cleanup()
		return nil, 0, noop, err
	}
	return f, n, cleanup, nil
}

// FetchURL pre-signs a GET for ref, valid for presignTTL from now. ref is
// either the s3://<bucket>/<key> reference Put returns or, for apps deployed
// before references were made durable, a pre-signed https URL for an object
// in this store's bucket: that URL's key is re-signed, so its expiry no
// longer matters. Any other reference (a served URL, a pre-signed URL for
// another bucket) is returned unchanged.
func (s *s3Store) FetchURL(ctx context.Context, ref string) (string, error) {
	key, ok, err := s.keyFor(ref)
	if err != nil {
		return "", err
	}
	if !ok {
		return ref, nil
	}
	req, err := s.presign.PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	}, s3.WithPresignExpires(s.presignTTL))
	if err != nil {
		return "", fmt.Errorf("tarball s3: presign %s: %w", key, err)
	}
	return req.URL, nil
}

// keyFor maps ref to an object key in s.bucket. ok is false for a reference
// this store does not own and should pass through. Only source tarball keys
// (*.tar.gz, what Put writes) are signed, so a reference cannot be used to
// obtain a URL for anything else in a shared bucket.
func (s *s3Store) keyFor(ref string) (key string, ok bool, err error) {
	u, perr := url.Parse(ref)
	if perr != nil {
		if strings.HasPrefix(ref, s3Scheme) {
			return "", false, fmt.Errorf("tarball s3: invalid source reference %q: %w", ref, perr)
		}
		return "", false, nil
	}
	switch u.Scheme {
	case "s3":
		if u.Host != s.bucket {
			return "", false, fmt.Errorf("tarball s3: source reference %q is not in bucket %q", ref, s.bucket)
		}
		key = strings.TrimPrefix(u.Path, "/")
	case "http", "https":
		// Legacy pre-signed URL (SigV4 query auth). Path-style
		// (<endpoint>/<bucket>/<key>, custom endpoints) or virtual-hosted-style
		// (<bucket>.s3.<region>.amazonaws.com/<key>, AWS).
		q := u.Query()
		if q.Get("X-Amz-Signature") == "" && q.Get("X-Amz-Credential") == "" {
			return "", false, nil
		}
		p := strings.TrimPrefix(u.Path, "/")
		switch {
		case strings.HasPrefix(u.Hostname(), s.bucket+"."):
			key = p
		case strings.HasPrefix(p, s.bucket+"/"):
			key = strings.TrimPrefix(p, s.bucket+"/")
		default:
			return "", false, nil
		}
	default:
		return "", false, nil
	}
	if key == "" || !strings.HasSuffix(key, ".tar.gz") || strings.Contains(key, "/") {
		return "", false, fmt.Errorf("tarball s3: source reference %q does not name a source tarball", redactQuery(ref))
	}
	return key, true, nil
}

// redactQuery drops a URL's query string (a pre-signed URL's signature) so it
// is not echoed into errors, logs or conditions.
func redactQuery(ref string) string {
	if i := strings.IndexByte(ref, '?'); i >= 0 {
		return ref[:i]
	}
	return ref
}

func (s *s3Store) Delete(ctx context.Context, id string) error {
	key := objectName(id)
	if _, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	}); err != nil {
		return fmt.Errorf("tarball s3: delete %s: %w", key, err)
	}
	return nil
}
