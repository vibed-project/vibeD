package mcp

import (
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// listNames extracts the artifact names from a list_artifacts response.
func listNames(t *testing.T, out map[string]any) []string {
	t.Helper()
	arts, ok := out["artifacts"].([]any)
	if !ok {
		t.Fatalf("artifacts is %T, want array", out["artifacts"])
	}
	names := make([]string, 0, len(arts))
	for _, a := range arts {
		names = append(names, a.(map[string]any)["name"].(string))
	}
	return names
}

// ownedApp is liveApp plus the owner label List pre-filters on.
func ownedApp(name, owner, url string, phase vibedv1.Phase) *vibedv1.VibedApp {
	app := liveApp(name, owner, url, phase, nil)
	app.Labels = map[string]string{vibedv1.LabelOwner: vibedv1.SanitizeLabel(owner)}
	return app
}

func TestListArtifactsPaginates(t *testing.T) {
	svc := liveService(t,
		ownedApp("app-0", localOwner, "", vibedv1.PhaseReady),
		ownedApp("app-1", localOwner, "", vibedv1.PhaseReady),
		ownedApp("app-2", localOwner, "", vibedv1.PhaseReady),
		ownedApp("app-3", localOwner, "", vibedv1.PhaseReady),
		ownedApp("app-4", localOwner, "", vibedv1.PhaseReady),
		ownedApp("sleepy", localOwner, "", vibedv1.PhaseSuspended),
		ownedApp("other", "someone-else", "", vibedv1.PhaseReady),
	)
	cs := newSession(t, svc)

	cases := []struct {
		name       string
		args       map[string]any
		wantNames  string
		wantTotal  float64
		wantOffset float64
		wantLimit  float64
	}{
		{"defaults", map[string]any{}, "app-0,app-1,app-2,app-3,app-4,sleepy", 6, 0, 50},
		{"first page", map[string]any{"limit": 2}, "app-0,app-1", 6, 0, 2},
		{"second page", map[string]any{"offset": 2, "limit": 2}, "app-2,app-3", 6, 2, 2},
		{"last partial page", map[string]any{"offset": 4, "limit": 4}, "app-4,sleepy", 6, 4, 4},
		{"offset past end", map[string]any{"offset": 99, "limit": 2}, "", 6, 6, 2},
		{"limit capped", map[string]any{"limit": 1000}, "app-0,app-1,app-2,app-3,app-4,sleepy", 6, 0, 200},
		{"filter then page", map[string]any{"status": "running", "offset": 1, "limit": 2}, "app-1,app-2", 5, 1, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := callTool(t, cs, "list_artifacts", tc.args)
			assertKeys(t, out, "artifacts", "total", "offset", "limit")
			if got := strings.Join(listNames(t, out), ","); got != tc.wantNames {
				t.Errorf("artifacts = %q, want %q", got, tc.wantNames)
			}
			if out["total"] != tc.wantTotal || out["offset"] != tc.wantOffset || out["limit"] != tc.wantLimit {
				t.Errorf("total/offset/limit = %v/%v/%v, want %v/%v/%v",
					out["total"], out["offset"], out["limit"], tc.wantTotal, tc.wantOffset, tc.wantLimit)
			}
		})
	}
}

func TestListArtifactsRejectsNegativePaging(t *testing.T) {
	cs := newSession(t, liveService(t, ownedApp("app-0", localOwner, "", vibedv1.PhaseReady)))
	for _, args := range []map[string]any{{"offset": -1}, {"limit": -5}} {
		if msg := callToolExpectError(t, cs, "list_artifacts", args); !strings.Contains(msg, "must not be negative") {
			t.Errorf("args %v: error = %q, want a negative-value error", args, msg)
		}
	}
}

// A suspended app has no compute and no route, so it must read as
// "suspended" (never "running") in both list and status output.
func TestSuspendedAppIsNotRunning(t *testing.T) {
	cs := newSession(t, liveService(t,
		ownedApp("live", localOwner, "https://live.example.com", vibedv1.PhaseReady),
		ownedApp("sleepy", localOwner, "https://sleepy.example.com", vibedv1.PhaseSuspended),
	))

	out := callTool(t, cs, "list_artifacts", map[string]any{"status": "running"})
	if got := strings.Join(listNames(t, out), ","); got != "live" {
		t.Errorf("running filter = %q, want only %q", got, "live")
	}
	out = callTool(t, cs, "list_artifacts", map[string]any{"status": "suspended"})
	if got := strings.Join(listNames(t, out), ","); got != "sleepy" {
		t.Errorf("suspended filter = %q, want %q", got, "sleepy")
	}

	st := callTool(t, cs, "get_artifact_status", map[string]any{"artifact_id": "sleepy"})
	if st["status"] != "suspended" {
		t.Errorf("get_artifact_status status = %v, want suspended", st["status"])
	}
}

// A Ready app whose health checks fail must read as "unavailable", with the
// cause, in both list and status output.
func TestUnavailableAppIsNotRunning(t *testing.T) {
	down := ownedApp("down", localOwner, "https://down.example.com", vibedv1.PhaseReady)
	down.Status.Conditions = []metav1.Condition{
		{Type: vibedv1.ConditionReady, Status: metav1.ConditionTrue, Reason: "Running", Message: "user process listening"},
		{Type: vibedv1.ConditionAvailable, Status: metav1.ConditionFalse, Reason: "LoaderUnreachable", Message: "the workerd runtime does not answer"},
	}
	cs := newSession(t, liveService(t, ownedApp("live", localOwner, "https://live.example.com", vibedv1.PhaseReady), down))

	for status, want := range map[string]string{"running": "live", "unavailable": "down"} {
		out := callTool(t, cs, "list_artifacts", map[string]any{"status": status})
		if got := strings.Join(listNames(t, out), ","); got != want {
			t.Errorf("%s filter = %q, want only %q", status, got, want)
		}
	}
	st := callTool(t, cs, "get_artifact_status", map[string]any{"artifact_id": "down"})
	if st["status"] != "unavailable" || st["error"] != "the workerd runtime does not answer" {
		t.Errorf("status = %v, error = %v; want unavailable with the cause", st["status"], st["error"])
	}
}
