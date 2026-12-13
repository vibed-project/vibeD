package tarball

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/vibed-project/vibeD/internal/config"
)

// recordedReq is what an S3-compatible server sees from the store.
type recordedReq struct {
	method, path, host string
	header             http.Header
	body               []byte
}

// TestS3PutIsPlainSigV4 pins the wire format the store uses with a custom
// endpoint to what any S3-compatible service accepts: a path-style PUT with
// a Content-Length and a signed payload hash, and no flexible-checksum
// headers or aws-chunked encoding (which many non-AWS stores reject). It
// covers a seekable and an unseekable source.
func TestS3PutIsPlainSigV4(t *testing.T) {
	var mu sync.Mutex
	var got []recordedReq
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, recordedReq{r.Method, r.URL.Path, r.Host, r.Header.Clone(), b})
		mu.Unlock()
		w.Header().Set("ETag", `"x"`)
	}))
	defer srv.Close()

	st, err := newS3Store(config.S3TarballConfig{
		Endpoint: srv.URL, Bucket: "src", AccessKey: "ak", SecretKey: "sk",
	})
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte(strings.Repeat("vibed source ", 1000))
	sources := map[string]io.Reader{
		"seekable":   bytes.NewReader(payload),
		"unseekable": io.MultiReader(bytes.NewReader(payload)), // hides Seek
	}
	for name, r := range sources {
		got = nil
		if _, err := st.Put(context.Background(), "app.v1.0123456789abcdef0123456789abcdef", r); err != nil {
			t.Fatalf("%s: put: %v", name, err)
		}
		if len(got) != 1 {
			t.Fatalf("%s: %d requests, want 1", name, len(got))
		}
		req := got[0]
		if req.method != http.MethodPut || req.path != "/src/app.v1.0123456789abcdef0123456789abcdef.tar.gz" {
			t.Errorf("%s: %s %s, want path-style PUT /src/<key>", name, req.method, req.path)
		}
		if !bytes.Equal(req.body, payload) {
			t.Errorf("%s: body mangled (%d bytes, want %d): framing/encoding added", name, len(req.body), len(payload))
		}
		if cl := req.header.Get("Content-Length"); cl != "13000" {
			t.Errorf("%s: Content-Length = %q, want 13000", name, cl)
		}
		if ph := req.header.Get("X-Amz-Content-Sha256"); len(ph) != 64 {
			t.Errorf("%s: X-Amz-Content-Sha256 = %q, want a signed hex payload hash", name, ph)
		}
		for h := range req.header {
			lh := strings.ToLower(h)
			if strings.HasPrefix(lh, "x-amz-checksum-") || lh == "x-amz-sdk-checksum-algorithm" || lh == "x-amz-trailer" || lh == "x-amz-decoded-content-length" {
				t.Errorf("%s: sends %s: S3-compatible services may reject flexible checksums", name, h)
			}
		}
		if ce := req.header.Get("Content-Encoding"); strings.Contains(ce, "aws-chunked") {
			t.Errorf("%s: Content-Encoding %q", name, ce)
		}
	}
}

func TestS3AddressingAndRegionDefaults(t *testing.T) {
	yes, no := true, false
	cases := []struct {
		name string
		cfg  config.S3TarballConfig
		want bool
	}{
		{"aws", config.S3TarballConfig{}, false},
		{"custom endpoint", config.S3TarballConfig{Endpoint: "https://s3.example"}, true},
		{"custom endpoint, virtual-hosted", config.S3TarballConfig{Endpoint: "https://s3.example", UsePathStyle: &no}, false},
		{"aws, path-style", config.S3TarballConfig{UsePathStyle: &yes}, true},
	}
	for _, tc := range cases {
		if got := usePathStyle(tc.cfg); got != tc.want {
			t.Errorf("%s: usePathStyle = %v, want %v", tc.name, got, tc.want)
		}
	}

	t.Setenv("AWS_REGION", "")
	t.Setenv("AWS_DEFAULT_REGION", "")
	t.Setenv("AWS_CONFIG_FILE", t.TempDir()+"/none")
	awsCfg, err := loadAWSConfig(context.Background(), config.S3TarballConfig{Bucket: "b", AccessKey: "a", SecretKey: "s"})
	if err != nil {
		t.Fatal(err)
	}
	if awsCfg.Region != "us-east-1" {
		t.Errorf("region = %q, want us-east-1 when none is configured", awsCfg.Region)
	}
}

func TestSeekableBody(t *testing.T) {
	r := bytes.NewReader([]byte("0123456789"))
	_, _ = r.Seek(3, io.SeekStart)
	body, n, cleanup, err := seekableBody(r)
	if err != nil || n != 7 {
		t.Fatalf("seekable: n=%d err=%v, want 7 bytes from the current offset", n, err)
	}
	cleanup()
	if b, _ := io.ReadAll(body); string(b) != "3456789" {
		t.Errorf("seekable: read %q", b)
	}

	body, n, cleanup, err = seekableBody(io.MultiReader(strings.NewReader("abc")))
	if err != nil || n != 3 {
		t.Fatalf("unseekable: n=%d err=%v", n, err)
	}
	if b, _ := io.ReadAll(body); string(b) != "abc" {
		t.Errorf("unseekable: read %q", b)
	}
	cleanup()
}
