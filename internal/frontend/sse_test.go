package frontend

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	vibedauth "github.com/vibed-project/vibeD/internal/auth"
	"github.com/vibed-project/vibeD/internal/events"
	"github.com/vibed-project/vibeD/internal/metrics"
)

// TestHandleSSEWritesPrecomputedPayload asserts the SSE handler streams the
// exact bytes Publish pre-marshaled, rather than re-encoding per connection.
func TestHandleSSEWritesPrecomputedPayload(t *testing.T) {
	bus := events.NewEventBus()
	srv := httptest.NewServer(handleSSE(bus, metrics.New()))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Parallel subscription: captures the published events (with their
	// Publish-assigned IDs and cached payloads) for comparison below.
	capture, unsubCapture := bus.Subscribe(ctx)
	defer unsubCapture()

	// The handler only subscribes once the request reaches it, so republish
	// until the first event makes it through the stream.
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			bus.Publish(events.Event{
				Type:       events.ArtifactStatusChanged,
				ArtifactID: "app-1",
				Name:       "app-1",
				OwnerID:    "alice",
				Status:     "Ready",
				Phase:      "Ready",
				URL:        "https://app-1.example.com",
				Template:   "node-24",
				Timestamp:  time.Unix(1700000000, 0).UTC(),
			})
			select {
			case <-stop:
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("connect SSE: %v", err)
	}
	defer resp.Body.Close()

	// Read the first full SSE frame (id + data lines).
	var id, data string
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() && (id == "" || data == "") {
		line := scanner.Text()
		if v, ok := strings.CutPrefix(line, "id: "); ok && id == "" {
			id = v
		}
		if v, ok := strings.CutPrefix(line, "data: "); ok && data == "" {
			data = v
		}
	}
	if id == "" || data == "" {
		t.Fatalf("incomplete SSE frame: id=%q data=%q (scan err: %v)", id, data, scanner.Err())
	}

	// Match the frame to the captured event by ID and require byte equality
	// with the pre-marshaled payload.
	deadline := time.After(2 * time.Second)
	for {
		select {
		case ev := <-capture:
			if ev.ID != id {
				continue // earlier publish the handler missed
			}
			if want := string(ev.Payload()); data != want {
				t.Fatalf("data line = %s, want pre-marshaled payload %s", data, want)
			}
			return
		case <-deadline:
			t.Fatalf("never captured event with ID %s", id)
		}
	}
}

// TestSSELimiterCaps covers the global and per-user caps, including that the
// check-and-reserve is atomic: concurrent connects never overshoot the cap.
func TestSSELimiterCaps(t *testing.T) {
	l := newSSELimiter(3, 2)
	if got := l.acquire("alice"); got != 0 {
		t.Fatalf("alice #1 = %d, want 0", got)
	}
	if got := l.acquire("alice"); got != 0 {
		t.Fatalf("alice #2 = %d, want 0", got)
	}
	if got := l.acquire("alice"); got != http.StatusTooManyRequests {
		t.Fatalf("alice #3 = %d, want 429 (per-user cap)", got)
	}
	if got := l.acquire("bob"); got != 0 {
		t.Fatalf("bob #1 = %d, want 0", got)
	}
	if got := l.acquire("carol"); got != http.StatusServiceUnavailable {
		t.Fatalf("carol #1 = %d, want 503 (global cap)", got)
	}
	l.release("alice")
	if got := l.acquire("alice"); got != 0 {
		t.Fatalf("alice after release = %d, want 0", got)
	}
	l.release("alice")
	l.release("alice")
	l.release("bob")
	if n := l.open(); n != 0 || len(l.byUser) != 0 {
		t.Fatalf("after releasing all: open=%d byUser=%v, want 0/empty", n, l.byUser)
	}

	// Anonymous (auth disabled) streams are bounded by the global cap only.
	const total = 50
	l = newSSELimiter(total, 1)
	var (
		wg sync.WaitGroup
		ok atomic.Int64
	)
	for range total * 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if l.acquire("") == 0 {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	if got := ok.Load(); got != total {
		t.Fatalf("concurrent acquires admitted %d, want exactly %d", got, total)
	}
}

// TestHandleSSEPerUserCap: one user cannot hold more than the per-user number
// of streams, while another user still gets in.
func TestHandleSSEPerUserCap(t *testing.T) {
	bus := events.NewEventBus()
	h := sseHandler(bus, metrics.New(), newSSELimiter(10, 1), time.Second)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h(w, r.WithContext(vibedauth.WithUserID(r.Context(), r.URL.Query().Get("user"))))
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	get := func(user string) *http.Response {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"?user="+user, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("connect %s: %v", user, err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		return resp
	}

	// Headers are only flushed with the first frame, so publish until the
	// first stream has returned its response.
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			bus.Publish(events.Event{Type: events.ArtifactStatusChanged, ArtifactID: "a"})
			select {
			case <-stop:
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
	}()

	if resp := get("alice"); resp.StatusCode != http.StatusOK {
		t.Fatalf("alice #1 = %d, want 200", resp.StatusCode)
	}
	if resp := get("alice"); resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("alice #2 = %d, want 429", resp.StatusCode)
	}
	if resp := get("bob"); resp.StatusCode != http.StatusOK {
		t.Fatalf("bob #1 = %d, want 200", resp.StatusCode)
	}
}

// TestHandleSSEStalledClientReleasesSlot: a client that connects and then
// stops reading must not hold its stream (and connection slot) forever. Once
// the socket buffers fill, the per-write deadline fails the write and the
// handler returns.
func TestHandleSSEStalledClientReleasesSlot(t *testing.T) {
	bus := events.NewEventBus()
	limiter := newSSELimiter(10, 10)
	srv := httptest.NewServer(sseHandler(bus, metrics.New(), limiter, 200*time.Millisecond))
	defer srv.Close()

	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	_ = conn.(*net.TCPConn).SetReadBuffer(4096)
	if _, err := fmt.Fprintf(conn, "GET / HTTP/1.1\r\nHost: test\r\n\r\n"); err != nil {
		t.Fatalf("send request: %v", err)
	}
	// Never read from conn from here on.

	big := strings.Repeat("x", 256<<10)
	deadline := time.Now().Add(15 * time.Second)
	connected := false
	for time.Now().Before(deadline) {
		n := limiter.open()
		if n == 1 {
			connected = true
		}
		if connected && n == 0 {
			return // the handler gave up on the stalled client
		}
		bus.Publish(events.Event{Type: events.ArtifactStatusChanged, ArtifactID: "a", Name: big})
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("stalled SSE client still holds its slot after 15s (connected=%v)", connected)
}
