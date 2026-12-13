package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vibed-project/vibeD/internal/audit"
	vibedauth "github.com/vibed-project/vibeD/internal/auth"
	"github.com/vibed-project/vibeD/internal/authz"
	"github.com/vibed-project/vibeD/internal/store"
	"github.com/vibed-project/vibeD/pkg/api"
)

// quietLogger keeps the test output clean — auditHandler logs on the error
// path which we exercise deliberately.
func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
}

func seedRecorder(t *testing.T) *audit.Recorder {
	t.Helper()
	rec := audit.New(store.NewMemoryStore(), quietLogger(), false)
	ctx := vibedauth.WithUserID(context.Background(), "alice")
	for _, e := range []struct{ action, target, outcome, detail string }{
		{"deploy", "app1", "ok", ""},
		{"deploy", "app2", "denied", "quota exceeded"},
		{"delete", "app1", "ok", ""},
	} {
		if err := rec.Record(ctx, e.action, e.target, e.outcome, e.detail); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	return rec
}

// TestAuditHandlerRequiresAdmin locks in the auth gate: a request without
// the admin role gets 403, not the events list. This is the single line of
// defense against a non-admin reading the governance trail.
func TestAuditHandlerRequiresAdmin(t *testing.T) {
	h := auditHandler(seedRecorder(t), nil, quietLogger())
	req := httptest.NewRequest(http.MethodGet, "/v1/audit", nil)
	req = req.WithContext(vibedauth.WithUserID(req.Context(), "alice")) // user, but not admin
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403; body=%s", rec.Code, rec.Body.String())
	}
}

func TestAuditHandlerReturnsEventsForAdmin(t *testing.T) {
	h := auditHandler(seedRecorder(t), nil, quietLogger())
	req := httptest.NewRequest(http.MethodGet, "/v1/audit", nil)
	req = req.WithContext(vibedauth.WithRole(vibedauth.WithUserID(req.Context(), "admin"), "admin"))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	var resp struct {
		Events []api.AuditEvent `json:"events"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Events) != 3 {
		t.Errorf("got %d events, want 3", len(resp.Events))
	}
}

// TestAuditHandlerFiltersByQuery exercises the actor/action/app/limit
// parameters — the surface CLI/admin clients rely on for incident triage.
func TestAuditHandlerFiltersByQuery(t *testing.T) {
	h := auditHandler(seedRecorder(t), nil, quietLogger())

	cases := []struct {
		name      string
		query     string
		wantCount int
	}{
		{"by action", "?action=deploy", 2},
		{"by app", "?app=app1", 2},
		{"by actor", "?actor=alice", 3},
		{"by action+app", "?action=deploy&app=app1", 1},
		{"limit caps result", "?limit=1", 1},
		{"unknown actor returns empty", "?actor=ghost", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/v1/audit"+tc.query, nil)
			req = req.WithContext(vibedauth.WithRole(vibedauth.WithUserID(req.Context(), "admin"), "admin"))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
			}
			var resp struct {
				Events []api.AuditEvent `json:"events"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if len(resp.Events) != tc.wantCount {
				t.Errorf("got %d events, want %d (events=%+v)", len(resp.Events), tc.wantCount, resp.Events)
			}
		})
	}
}

type auditAuthorizer struct {
	allow bool
	got   []authz.Request
}

func (a *auditAuthorizer) Authorize(_ context.Context, req authz.Request) error {
	a.got = append(a.got, req)
	if a.allow {
		return nil
	}
	return &authz.DeniedError{Action: req.Action}
}

// TestAuditHandlerUsesAuthorizer: reading the audit trail is ActionAuditRead.
// A registered Authorizer decides it (it may grant an auditor who is not an
// admin, or deny an admin); without one the default stays admin-only (above).
func TestAuditHandlerUsesAuthorizer(t *testing.T) {
	call := func(a authz.Authorizer, role string) int {
		req := httptest.NewRequest(http.MethodGet, "/v1/audit", nil)
		ctx := vibedauth.WithUserID(req.Context(), "auditor")
		if role != "" {
			ctx = vibedauth.WithRole(ctx, role)
		}
		rec := httptest.NewRecorder()
		auditHandler(seedRecorder(t), a, quietLogger()).ServeHTTP(rec, req.WithContext(ctx))
		return rec.Code
	}

	grant := &auditAuthorizer{allow: true}
	if code := call(grant, "user"); code != http.StatusOK {
		t.Errorf("authorizer grants non-admin: got %d, want 200", code)
	}
	if len(grant.got) != 1 || grant.got[0].Action != authz.ActionAuditRead ||
		grant.got[0].Subject != "auditor" || grant.got[0].Resource.Kind != "audit" {
		t.Errorf("authorizer requests = %+v, want one audit.read by auditor", grant.got)
	}
	if code := call(&auditAuthorizer{}, "admin"); code != http.StatusForbidden {
		t.Errorf("authorizer denies admin: got %d, want 403", code)
	}
}
