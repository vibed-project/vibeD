package workerd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// clientAgainst points a Client at a single httptest server, ignoring the
// shard math (1 replica) so we can exercise the request/response contract.
func clientAgainst(t *testing.T, srv *httptest.Server) *Client {
	t.Helper()
	u, _ := url.Parse(srv.URL)
	return &Client{
		Replicas:    1,
		ControlPort: portOf(t, u.Host),
		ReplicaHost: func(int) string { return hostOf(u.Host) },
		Token:       "tok",
	}
}

func TestClientDeployReturnsTarget(t *testing.T) {
	var gotBody DeployRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/deploy" || r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_ = json.NewEncoder(w).Encode(DeployResponse{Port: 9137})
	}))
	defer srv.Close()

	c := clientAgainst(t, srv)
	target, err := c.Deploy(context.Background(), "myapp", "http://store/s.tgz", "worker.js")
	if err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	if target.Port != 9137 {
		t.Errorf("port = %d, want 9137", target.Port)
	}
	if !strings.HasSuffix(target.Addr(), ":9137") {
		t.Errorf("addr = %q, want host:9137", target.Addr())
	}
	if gotBody.AppID != "myapp" || gotBody.SourceURL != "http://store/s.tgz" || gotBody.Entrypoint != "worker.js" {
		t.Errorf("request body mismatch: %+v", gotBody)
	}
}

func TestClientDeploySurfacesError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "no entry module", http.StatusBadRequest)
	}))
	defer srv.Close()

	c := clientAgainst(t, srv)
	_, err := c.Deploy(context.Background(), "app", "http://x", "")
	if err == nil || !strings.Contains(err.Error(), "no entry module") {
		t.Fatalf("expected surfaced 400 body, got %v", err)
	}
}

func TestClientRemoveTreats404AsSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.WriteHeader(http.StatusNotFound) // already gone
	}))
	defer srv.Close()

	c := clientAgainst(t, srv)
	if err := c.Remove(context.Background(), "app"); err != nil {
		t.Errorf("Remove should treat 404 as success, got %v", err)
	}
}

func TestShardIsStableAndInRange(t *testing.T) {
	c := &Client{Replicas: 4, ReplicaHost: func(int) string { return "h" }}
	first := c.shard("some-app")
	for i := 0; i < 10; i++ {
		if c.shard("some-app") != first {
			t.Fatal("shard not stable for the same id")
		}
	}
	if first < 0 || first >= 4 {
		t.Errorf("shard %d out of range [0,4)", first)
	}
	// Single replica always shards to 0.
	one := &Client{Replicas: 1, ReplicaHost: func(int) string { return "h" }}
	if one.shard("anything") != 0 {
		t.Error("single-replica shard must be 0")
	}
}

// --- host:port parsing helpers for the test ---

func hostOf(hostport string) string {
	if i := strings.LastIndex(hostport, ":"); i >= 0 {
		return hostport[:i]
	}
	return hostport
}

func portOf(t *testing.T, hostport string) int {
	i := strings.LastIndex(hostport, ":")
	if i < 0 {
		t.Fatalf("no port in %q", hostport)
	}
	var p int
	if _, err := fmt.Sscanf(hostport[i+1:], "%d", &p); err != nil {
		t.Fatalf("bad port in %q: %v", hostport, err)
	}
	return p
}

func TestClientStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/apps/loaded":
			_ = json.NewEncoder(w).Encode(AppStatus{Port: 9142})
		case "/apps/broken":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := clientAgainst(t, srv)
	ctx := context.Background()

	target, loaded, err := c.Status(ctx, "loaded")
	if err != nil || !loaded || target.Port != 9142 {
		t.Errorf("Status(loaded) = %+v, %v, %v; want port 9142, true, nil", target, loaded, err)
	}
	if _, loaded, err := c.Status(ctx, "gone"); err != nil || loaded {
		t.Errorf("Status(gone) = %v, %v; want false, nil", loaded, err)
	}
	if _, _, err := c.Status(ctx, "broken"); err == nil {
		t.Error("Status(broken): want an error on 500, not a verdict")
	}
}

// roundTripFunc lets a test answer every replica's requests in process.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// RemoveFrom unloads an app only from a current replica it no longer shards
// to; its own shard (the live worker) and hosts that are no longer replicas
// are never called.
func TestClientRemoveFromOnlyTouchesFormerReplica(t *testing.T) {
	var calls []string
	c := &Client{
		Replicas:    3,
		ControlPort: 9200,
		ReplicaHost: func(idx int) string { return fmt.Sprintf("r%d", idx) },
		HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls = append(calls, r.Method+" "+r.URL.Host+r.URL.Path)
			return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody, Request: r}, nil
		})},
	}
	own := c.shard("myapp")
	former := (own + 1) % c.Replicas

	ctx := context.Background()
	for _, host := range []string{c.ReplicaHost(own), "r7"} {
		if err := c.RemoveFrom(ctx, "myapp", host); err != nil {
			t.Fatalf("RemoveFrom(%s): %v", host, err)
		}
	}
	if len(calls) != 0 {
		t.Fatalf("RemoveFrom must not call the app's own shard or a non-replica, got %v", calls)
	}

	if err := c.RemoveFrom(ctx, "myapp", c.ReplicaHost(former)); err != nil {
		t.Fatalf("RemoveFrom(former): %v", err)
	}
	want := fmt.Sprintf("DELETE r%d:9200/apps/myapp", former)
	if len(calls) != 1 || calls[0] != want {
		t.Errorf("calls = %v, want [%s]", calls, want)
	}
}
