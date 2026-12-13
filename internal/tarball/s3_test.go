package tarball

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/vibed-project/vibeD/internal/config"
)

// fakeObjects records PutObject/DeleteObject calls.
type fakeObjects struct {
	puts, deletes []string
}

func (f *fakeObjects) PutObject(_ context.Context, in *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	_, _ = io.Copy(io.Discard, in.Body)
	f.puts = append(f.puts, *in.Bucket+"/"+*in.Key)
	return &s3.PutObjectOutput{}, nil
}

func (f *fakeObjects) DeleteObject(_ context.Context, in *s3.DeleteObjectInput, _ ...func(*s3.Options)) (*s3.DeleteObjectOutput, error) {
	f.deletes = append(f.deletes, *in.Bucket+"/"+*in.Key)
	return &s3.DeleteObjectOutput{}, nil
}

// fakePresigner returns a URL that encodes bucket, key, expiry and a call
// counter, so tests can check what was signed and that each call is fresh.
type fakePresigner struct {
	n int
}

func (f *fakePresigner) PresignGetObject(_ context.Context, in *s3.GetObjectInput, optFns ...func(*s3.PresignOptions)) (*v4.PresignedHTTPRequest, error) {
	var o s3.PresignOptions
	for _, fn := range optFns {
		fn(&o)
	}
	f.n++
	return &v4.PresignedHTTPRequest{
		URL: fmt.Sprintf("https://s3.test/%s/%s?X-Amz-Expires=%d&X-Amz-Signature=sig%d", *in.Bucket, *in.Key, int(o.Expires.Seconds()), f.n),
	}, nil
}

func newFakeS3(ttl time.Duration) (*s3Store, *fakeObjects, *fakePresigner) {
	obj, pre := &fakeObjects{}, &fakePresigner{}
	return &s3Store{client: obj, presign: pre, bucket: "sources", presignTTL: ttl}, obj, pre
}

// Put must persist a durable reference, not a pre-signed (expiring) URL.
func TestS3PutReturnsDurableRef(t *testing.T) {
	st, obj, pre := newFakeS3(15 * time.Minute)
	ref, err := st.Put(context.Background(), "shop.v1.abc", strings.NewReader("tgz"))
	if err != nil {
		t.Fatal(err)
	}
	if ref != "s3://sources/shop.v1.abc.tar.gz" {
		t.Fatalf("ref = %q, want s3://sources/shop.v1.abc.tar.gz", ref)
	}
	if len(obj.puts) != 1 || obj.puts[0] != "sources/shop.v1.abc.tar.gz" {
		t.Fatalf("puts = %v", obj.puts)
	}
	if pre.n != 0 {
		t.Fatalf("Put pre-signed %d URLs; signing belongs at hand-out time", pre.n)
	}
}

func TestS3FetchURLSignsFreshEachTime(t *testing.T) {
	st, _, _ := newFakeS3(10 * time.Minute)
	ctx := context.Background()
	u1, err := st.FetchURL(ctx, "s3://sources/shop.v1.abc.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	u2, err := st.FetchURL(ctx, "s3://sources/shop.v1.abc.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	if u1 != "https://s3.test/sources/shop.v1.abc.tar.gz?X-Amz-Expires=600&X-Amz-Signature=sig1" {
		t.Fatalf("u1 = %q (want key re-signed with the configured TTL)", u1)
	}
	if u1 == u2 {
		t.Fatal("FetchURL returned the same URL twice; each hand-out must be signed afresh")
	}
}

// Apps deployed before the fix hold a pre-signed https URL. When it points at
// this store's bucket, its key is re-signed so the old expiry no longer
// matters; anything else passes through unchanged.
func TestS3FetchURLLegacyRefs(t *testing.T) {
	st, _, _ := newFakeS3(15 * time.Minute)
	const fresh = "https://s3.test/sources/shop.v1.abc.tar.gz?X-Amz-Expires=900&X-Amz-Signature=sig1"
	cases := []struct {
		name, ref, want string
		wantErr         bool
	}{
		{
			name: "path-style (custom endpoint)",
			ref:  "http://seaweedfs.storage.svc:8333/sources/shop.v1.abc.tar.gz?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential=k%2F20260101%2Fus-east-1%2Fs3%2Faws4_request&X-Amz-Date=20260101T000000Z&X-Amz-Expires=900&X-Amz-SignedHeaders=host&X-Amz-Signature=deadbeef",
			want: fresh,
		},
		{
			name: "virtual-hosted (AWS)",
			ref:  "https://sources.s3.eu-central-1.amazonaws.com/shop.v1.abc.tar.gz?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Expires=900&X-Amz-Signature=deadbeef",
			want: fresh,
		},
		{
			name: "pre-signed URL for another bucket passes through",
			ref:  "https://other.s3.amazonaws.com/shop.v1.abc.tar.gz?X-Amz-Signature=deadbeef",
			want: "https://other.s3.amazonaws.com/shop.v1.abc.tar.gz?X-Amz-Signature=deadbeef",
		},
		{
			name: "served URL passes through",
			ref:  "http://vibed.vibed-system.svc.cluster.local:8080/internal/sources/shop.v1.abc.tar.gz",
			want: "http://vibed.vibed-system.svc.cluster.local:8080/internal/sources/shop.v1.abc.tar.gz",
		},
		{
			name:    "s3 ref for another bucket",
			ref:     "s3://other/shop.v1.abc.tar.gz",
			wantErr: true,
		},
		{
			name:    "s3 ref that is not a source tarball",
			ref:     "s3://sources/secrets.json",
			wantErr: true,
		},
		{
			name:    "nested key",
			ref:     "s3://sources/a/b.tar.gz",
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st.presign = &fakePresigner{}
			got, err := st.FetchURL(context.Background(), tc.ref)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("FetchURL(%q) = %q, want error", tc.ref, got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("FetchURL = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestS3FetchURLErrorRedactsSignature(t *testing.T) {
	st, _, _ := newFakeS3(time.Minute)
	_, err := st.FetchURL(context.Background(), "https://s3.test/sources/notes.txt?X-Amz-Signature=topsecret")
	if err == nil {
		t.Fatal("want error for a non-tarball key")
	}
	if strings.Contains(err.Error(), "topsecret") {
		t.Fatalf("error leaks the signature: %v", err)
	}
}

func TestNewResolver(t *testing.T) {
	r, err := NewResolver(config.TarballConfig{Backend: "served", Served: config.ServedTarballConfig{BasePath: "/nonexistent/should-not-be-created"}})
	if err != nil {
		t.Fatal(err)
	}
	const served = "http://vibed:8080/internal/sources/x.tar.gz"
	if got, _ := r.FetchURL(context.Background(), served); got != served {
		t.Fatalf("served ref changed: %q", got)
	}
	if _, err := r.FetchURL(context.Background(), "s3://b/x.tar.gz"); err == nil {
		t.Fatal("served resolver must reject s3:// refs it cannot sign")
	}

	r, err = NewResolver(config.TarballConfig{Backend: "s3", S3: config.S3TarballConfig{Bucket: "b", Region: "us-east-1", AccessKey: "AK", SecretKey: "SK", PresignTTL: "5m"}})
	if err != nil {
		t.Fatal(err)
	}
	u, err := r.FetchURL(context.Background(), "s3://b/x.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(u, "X-Amz-Signature=") || !strings.Contains(u, "X-Amz-Expires=300") || !strings.Contains(u, "x.tar.gz") {
		t.Fatalf("real presigner URL = %q, want a SigV4 pre-signed GET valid 5m", u)
	}

	if _, err := NewResolver(config.TarballConfig{Backend: "gcs"}); err == nil {
		t.Fatal("unknown backend should error")
	}
}

// TestLoadAWSConfigCredentials: without static keys the store must use the
// standard AWS credential chain (here: env vars), and static keys from the
// vibeD config take precedence when set. Before, no static keys meant no
// credentials at all, so every request to a private bucket went unsigned.
func TestLoadAWSConfigCredentials(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "env-akid")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "env-secret")
	t.Setenv("AWS_CONFIG_FILE", t.TempDir()+"/none")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", t.TempDir()+"/none")

	cases := []struct {
		name     string
		cfg      config.S3TarballConfig
		wantAKID string
	}{
		{"chain (env)", config.S3TarballConfig{Bucket: "b", Region: "eu-central-1"}, "env-akid"},
		{"static wins", config.S3TarballConfig{Bucket: "b", Region: "eu-central-1", AccessKey: "cfg-akid", SecretKey: "cfg-secret"}, "cfg-akid"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			awsCfg, err := loadAWSConfig(context.Background(), tc.cfg)
			if err != nil {
				t.Fatalf("loadAWSConfig: %v", err)
			}
			if awsCfg.Credentials == nil {
				t.Fatal("no credentials provider: requests would go unsigned")
			}
			creds, err := awsCfg.Credentials.Retrieve(context.Background())
			if err != nil {
				t.Fatalf("retrieve: %v", err)
			}
			if creds.AccessKeyID != tc.wantAKID {
				t.Errorf("access key = %q, want %q", creds.AccessKeyID, tc.wantAKID)
			}
			if awsCfg.Region != "eu-central-1" {
				t.Errorf("region = %q", awsCfg.Region)
			}
		})
	}
}
