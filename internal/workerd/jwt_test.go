package workerd

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vibed-project/vibeD/internal/runneragent"
	"github.com/vibed-project/vibeD/internal/sandboxauth"
)

// The controller's Client minting per-replica tokens against a loader Handler
// in jwt mode, end to end over HTTP.
func TestWorkerdJWTEndToEnd(t *testing.T) {
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := sandboxauth.NewSigner(k)
	if err != nil {
		t.Fatal(err)
	}
	keyDir := t.TempDir()
	pemBytes, _ := sandboxauth.MarshalPublicKeyPEM(signer.PublicKey())
	if err := os.WriteFile(filepath.Join(keyDir, "k.pem"), pemBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	const ns = "vibed-system"
	self := sandboxauth.WorkerdAudience(ns, "vibed-workerd-0")
	j, err := runneragent.NewJWTAuth(self, keyDir, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	h, _ := newHandler(t, map[string]string{"worker.js": "export default {}"}, nil)
	h.Verifier = j // Token "tok" is still set: it must be ignored now
	srv := httptest.NewServer(h.Routes())
	defer srv.Close()
	host, portStr, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	port, _ := strconv.Atoi(portStr)

	client := func(replicaName func(int) string) *Client {
		return &Client{
			Replicas: 1, ControlPort: port,
			ReplicaHost: func(int) string { return host },
			Token:       "tok",
			Creds: func(idx int, act string) (string, error) {
				return signer.Mint(sandboxauth.WorkerdAudience(ns, replicaName(idx)), act, 30*time.Second)
			},
			HTTP: &http.Client{Timeout: 5 * time.Second},
		}
	}
	right := client(func(idx int) string { return fmt.Sprintf("vibed-workerd-%d", idx) })
	if _, err := right.Deploy(context.Background(), "abc", "http://x/s.tgz", ""); err != nil {
		t.Fatalf("deploy with a token for this replica: %v", err)
	}
	if err := right.Remove(context.Background(), "abc"); err != nil {
		t.Fatalf("remove with a token for this replica: %v", err)
	}

	wrong := client(func(int) string { return "vibed-workerd-7" })
	if _, err := wrong.Deploy(context.Background(), "abc", "http://x/s.tgz", ""); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("token for another replica: got %v, want 401", err)
	}

	// The shared token alone no longer works.
	legacy := &Client{Replicas: 1, ControlPort: port, ReplicaHost: func(int) string { return host }, Token: "tok"}
	if _, err := legacy.Deploy(context.Background(), "abc", "http://x/s.tgz", ""); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("shared token in jwt mode: got %v, want 401", err)
	}

	// A remove token can't deploy.
	tok, _ := signer.Mint(self, sandboxauth.ActRemove, 30*time.Second)
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/deploy", strings.NewReader(`{"app_id":"x","source_url":"http://x/s.tgz"}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("deploy with a remove token: %d, want 401", resp.StatusCode)
	}
}

// Credential errors stop the call before anything is sent.
func TestWorkerdClientCredsErrorSendsNothing(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	defer srv.Close()
	host, portStr, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	port, _ := strconv.Atoi(portStr)
	c := &Client{Replicas: 1, ControlPort: port, ReplicaHost: func(int) string { return host },
		Creds: func(int, string) (string, error) { return "", fmt.Errorf("no key") }}
	if _, err := c.Deploy(context.Background(), "a", "http://x", ""); err == nil {
		t.Fatal("deploy succeeded without credentials")
	}
	if err := c.Remove(context.Background(), "a"); err == nil {
		t.Fatal("remove succeeded without credentials")
	}
	if hits != 0 {
		t.Fatalf("%d requests sent despite credential errors", hits)
	}
}
