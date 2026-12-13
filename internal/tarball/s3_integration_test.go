//go:build s3compat

package tarball

// Run against a real S3-compatible service:
//
//	VIBED_S3_ENDPOINT=http://localhost:9000 VIBED_S3_ACCESS_KEY=... \
//	VIBED_S3_SECRET_KEY=... VIBED_S3_BUCKET=vibed-test \
//	go test -tags s3compat -run TestS3Compat ./internal/tarball/
//
// The bucket must exist, or set VIBED_S3_CREATE_BUCKET=1. The test uploads (seekable and streamed), fetches
// through a pre-signed URL the way the agent does, re-signs a legacy URL,
// and deletes.

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/vibed-project/vibeD/internal/config"
)

func TestS3CompatRoundTrip(t *testing.T) {
	ep := os.Getenv("VIBED_S3_ENDPOINT")
	if ep == "" {
		t.Skip("VIBED_S3_ENDPOINT not set")
	}
	cfg := config.S3TarballConfig{
		Endpoint:  ep,
		Bucket:    os.Getenv("VIBED_S3_BUCKET"),
		Region:    os.Getenv("VIBED_S3_REGION"),
		AccessKey: os.Getenv("VIBED_S3_ACCESS_KEY"),
		SecretKey: os.Getenv("VIBED_S3_SECRET_KEY"),
	}
	st, err := newS3Store(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if os.Getenv("VIBED_S3_CREATE_BUCKET") != "" {
		c := st.client.(*s3.Client)
		if _, err := c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: &cfg.Bucket}); err != nil && !strings.Contains(err.Error(), "BucketAlready") {
			t.Fatalf("create bucket: %v", err)
		}
	}
	payload := bytes.Repeat([]byte("vibed\x00source\xff"), 70000) // ~1 MiB, binary

	get := func(t *testing.T, url string) (int, []byte) {
		t.Helper()
		resp, err := http.Get(url)
		if err != nil {
			t.Fatalf("GET pre-signed URL: %v", err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b
	}

	for name, src := range map[string]func() io.Reader{
		"seekable": func() io.Reader { return bytes.NewReader(payload) },
		"streamed": func() io.Reader { return io.MultiReader(bytes.NewReader(payload)) },
	} {
		t.Run(name, func(t *testing.T) {
			id := "compat-" + name + ".v1.0123456789abcdef0123456789abcdef"
			ref, err := st.Put(ctx, id, src())
			if err != nil {
				t.Fatalf("put: %v", err)
			}
			if want := "s3://" + cfg.Bucket + "/" + id + ".tar.gz"; ref != want {
				t.Fatalf("ref = %q, want %q", ref, want)
			}
			url, err := st.FetchURL(ctx, ref)
			if err != nil {
				t.Fatalf("presign: %v", err)
			}
			code, body := get(t, url)
			if code != 200 || !bytes.Equal(body, payload) {
				t.Fatalf("GET = %d, %d bytes (want 200, %d bytes): %.200s", code, len(body), len(payload), body)
			}
			// A legacy pre-signed URL (with a dead signature) is re-signed.
			legacy := strings.SplitN(url, "?", 2)[0] + "?X-Amz-Signature=dead&X-Amz-Credential=x"
			url2, err := st.FetchURL(ctx, legacy)
			if err != nil {
				t.Fatalf("re-sign legacy: %v", err)
			}
			if code, _ := get(t, url2); code != 200 {
				t.Fatalf("GET re-signed legacy URL = %d", code)
			}
			if err := st.Delete(ctx, id); err != nil {
				t.Fatalf("delete: %v", err)
			}
			if code, _ := get(t, url); code == 200 {
				t.Fatal("object still served after delete")
			}
		})
	}
}
