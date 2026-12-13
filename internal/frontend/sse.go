package frontend

import (
	"fmt"
	"net/http"
	"sync"
	"time"

	vibedauth "github.com/vibed-project/vibeD/internal/auth"
	"github.com/vibed-project/vibeD/internal/events"
	"github.com/vibed-project/vibeD/internal/metrics"
)

const (
	// maxSSEConnections caps concurrent dashboard event streams across all
	// clients.
	maxSSEConnections = 100
	// maxSSEConnectionsPerUser caps concurrent streams for one authenticated
	// user, so a single client cannot occupy the whole global budget. A
	// dashboard opens one stream per tab.
	maxSSEConnectionsPerUser = 10
	// sseWriteTimeout bounds each event or heartbeat write. The HTTP server
	// leaves WriteTimeout unset for long-lived streams, so without a
	// per-write deadline a client that stops reading blocks the handler (and
	// holds its connection slot) forever once the socket buffer fills.
	sseWriteTimeout = 10 * time.Second
)

// sseLimiter counts open SSE streams globally and per user. acquire checks and
// reserves a slot in one critical section, so concurrent connects cannot
// overshoot either cap.
type sseLimiter struct {
	maxTotal   int
	maxPerUser int

	mu     sync.Mutex
	total  int
	byUser map[string]int
}

func newSSELimiter(maxTotal, maxPerUser int) *sseLimiter {
	return &sseLimiter{maxTotal: maxTotal, maxPerUser: maxPerUser, byUser: map[string]int{}}
}

// acquire reserves a stream slot for user and returns 0, or returns the HTTP
// status to reject with: 503 when the global cap is reached, 429 when user is
// already at the per-user cap. An empty user (auth disabled) is bounded by the
// global cap only. Each successful acquire must be paired with release.
func (l *sseLimiter) acquire(user string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.total >= l.maxTotal {
		return http.StatusServiceUnavailable
	}
	if user != "" && l.byUser[user] >= l.maxPerUser {
		return http.StatusTooManyRequests
	}
	l.total++
	if user != "" {
		l.byUser[user]++
	}
	return 0
}

func (l *sseLimiter) release(user string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.total--
	if user != "" {
		if l.byUser[user]--; l.byUser[user] <= 0 {
			delete(l.byUser, user)
		}
	}
}

func (l *sseLimiter) open() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.total
}

// handleSSE returns an HTTP handler that streams artifact lifecycle events
// using Server-Sent Events (SSE). Each connected client receives all events
// published to the EventBus for the duration of the connection.
//
// The handler sends a heartbeat comment every 30 seconds to keep the
// connection alive through proxies and load balancers.
func handleSSE(bus *events.EventBus, m *metrics.Metrics) http.HandlerFunc {
	return sseHandler(bus, m, newSSELimiter(maxSSEConnections, maxSSEConnectionsPerUser), sseWriteTimeout)
}

func sseHandler(bus *events.EventBus, m *metrics.Metrics, limiter *sseLimiter, writeTimeout time.Duration) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Determine the authenticated user for event filtering and the
		// per-user cap. When auth is disabled (empty userID), all events are
		// sent.
		userID := vibedauth.UserIDFromContext(r.Context())
		isAdmin := vibedauth.IsAdmin(r.Context())

		switch limiter.acquire(userID) {
		case 0:
		case http.StatusTooManyRequests:
			http.Error(w, "too many SSE connections for this user", http.StatusTooManyRequests)
			return
		default:
			http.Error(w, "too many SSE connections", http.StatusServiceUnavailable)
			return
		}
		defer limiter.release(userID)

		if _, ok := w.(http.Flusher); !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		rc := http.NewResponseController(w)

		// write sends one frame under a write deadline. A write that misses
		// the deadline (the client stopped reading) fails and ends the
		// stream. The deadline is cleared again after a successful write: on
		// HTTP/2 an expired deadline resets the stream even while idle.
		write := func(format string, args ...any) error {
			// ErrNotSupported (a writer without deadline support) is not
			// fatal; the stream still works, just without the bound.
			_ = rc.SetWriteDeadline(time.Now().Add(writeTimeout))
			if _, err := fmt.Fprintf(w, format, args...); err != nil {
				return err
			}
			if err := rc.Flush(); err != nil {
				return err
			}
			_ = rc.SetWriteDeadline(time.Time{})
			return nil
		}

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no") // Disable nginx buffering

		m.SSEConnectionsActive.Inc()
		defer m.SSEConnectionsActive.Dec()

		ch, unsub := bus.Subscribe(r.Context())
		defer unsub()

		// Heartbeat every 30 seconds to keep connection alive.
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()

		for {
			select {
			case event, ok := <-ch:
				if !ok {
					return
				}
				// Filter events by ownership: admins and unauthenticated (auth disabled) see all.
				if userID != "" && !isAdmin && event.OwnerID != "" && event.OwnerID != userID {
					continue
				}
				// Payload is marshaled once in Publish; every connection
				// writes the same cached bytes.
				if err := write("id: %s\nevent: %s\ndata: %s\n\n", event.ID, event.Type, event.Payload()); err != nil {
					return
				}

			case <-ticker.C:
				if err := write(": heartbeat\n\n"); err != nil {
					return
				}

			case <-r.Context().Done():
				return
			}
		}
	}
}
