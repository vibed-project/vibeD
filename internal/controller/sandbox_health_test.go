package controller

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/vibed-project/vibeD/internal/runneragent"
	"github.com/vibed-project/vibeD/internal/sandboxauth"
	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// fakeAgentStatus answers Status with a fixed reply.
type fakeAgentStatus struct {
	st     *runneragent.StatusResponse
	err    error
	target string
}

func (f *fakeAgentStatus) Status(_ context.Context, target string, _ *vibedv1.VibedApp) (*runneragent.StatusResponse, error) {
	f.target = target
	return f.st, f.err
}

// readySandboxApp is Ready on the built-in backend, as reconcile leaves it.
func readySandboxApp(name string) *vibedv1.VibedApp {
	app := pluginApp(name)
	now := metav1.NewTime(time.Now().Truncate(time.Second))
	app.Status = vibedv1.VibedAppStatus{
		// What DummyClaimer reports, so reconcile sees the same sandbox.
		Phase: vibedv1.PhaseReady, Backend: BackendAgentSandbox, SandboxRef: "dummy-sandbox-" + string(app.UID), PodIP: "10.0.0.1",
		LastDeployedAt: &now,
	}
	return app
}

func TestAgentStatusHealth(t *testing.T) {
	yes, no, code := true, false, 137
	for name, tc := range map[string]struct {
		st         runneragent.StatusResponse
		ok         bool
		wantReason string
		wantInMsg  string
	}{
		"running and listening":  {runneragent.StatusResponse{State: runneragent.StateRunning, Listening: &yes}, true, "", ""},
		"running, older agent":   {runneragent.StatusResponse{State: runneragent.StateRunning}, true, "", ""},
		"running, not listening": {runneragent.StatusResponse{State: runneragent.StateRunning, Listening: &no, AppPort: 8080}, false, ReasonNotListening, "port 8080"},
		"exited":                 {runneragent.StatusResponse{State: runneragent.StateExited}, false, ReasonProcessExited, "redeploy"},
		"failed":                 {runneragent.StatusResponse{State: runneragent.StateFailed, ExitCode: &code, Error: "oom"}, false, ReasonProcessFailed, "code 137: oom"},
		"idle":                   {runneragent.StatusResponse{State: runneragent.StateIdle}, false, ReasonNoProcess, ""},
		"unknown state":          {runneragent.StatusResponse{State: "dancing"}, false, ReasonHealthCheckFailed, "dancing"},
	} {
		h := agentStatusHealth(&tc.st)
		if h.OK != tc.ok || h.Reason != tc.wantReason || !strings.Contains(h.Message, tc.wantInMsg) {
			t.Errorf("%s: got %+v, want ok=%v reason=%q message with %q", name, h, tc.ok, tc.wantReason, tc.wantInMsg)
		}
	}
}

func TestSandboxHealthOnlyWithTheFlag(t *testing.T) {
	app := readySandboxApp("s")
	r := newReconciler(t, app, func(r *Reconciler) { r.Health = NewHealthMonitor(HealthConfig{}) })
	if name, probe := r.healthCheckFor(app); name != BackendAgentSandbox || probe != nil {
		t.Errorf("without AgentStatus: got %q, check=%v; want no check", name, probe != nil)
	}
	if got, _ := runOnce(t, r, app); available(got) != nil {
		t.Error("without AgentStatus: want no Available condition")
	}

	r.AgentStatus = &fakeAgentStatus{st: &runneragent.StatusResponse{State: runneragent.StateRunning}}
	if _, probe := r.healthCheckFor(app); probe == nil {
		t.Error("with AgentStatus: want a check")
	}
}

func TestSandboxHealthEndToEnd(t *testing.T) {
	app := readySandboxApp("s")
	fa := &fakeAgentStatus{st: &runneragent.StatusResponse{State: runneragent.StateExited}}
	r := newReconciler(t, app, func(r *Reconciler) {
		r.Health = NewHealthMonitor(HealthConfig{})
		r.AgentStatus = fa
	})
	got, _ := runOnce(t, r, app)
	if c := available(got); c == nil || c.Status != metav1.ConditionTrue {
		t.Fatalf("a fresh Ready app starts available, got %+v", c)
	}
	for range 3 {
		checkNow(t, r, app)
	}
	got, _ = runOnce(t, r, app)
	if c := available(got); got.Status.Phase != vibedv1.PhaseReady || c == nil || c.Reason != ReasonProcessExited {
		t.Errorf("phase %s, Available %+v; want Ready and ProcessExited", got.Status.Phase, c)
	}
	if fa.target != "10.0.0.1:9000" {
		t.Errorf("asked %q, want the agent's control port", fa.target)
	}
}

func TestSandboxHealthErrors(t *testing.T) {
	r := newReconciler(t, readySandboxApp("s"))

	r.AgentStatus = &fakeAgentStatus{err: &net.OpError{Op: "dial", Err: errors.New("connection refused")}}
	if h, err := r.sandboxHealth(context.Background(), readySandboxApp("s")); err != nil || h.Reason != ReasonAgentUnreachable {
		t.Errorf("network error: got %+v, %v; want AgentUnreachable", h, err)
	}

	// Anything else (a refused credential, a 401) is a failed check with
	// the error as its message, not "unreachable".
	r.AgentStatus = &fakeAgentStatus{err: errors.New("pod predates per-sandbox tokens")}
	if _, err := r.sandboxHealth(context.Background(), readySandboxApp("s")); err == nil {
		t.Error("credential error: want it returned")
	}

	noIP := readySandboxApp("s")
	noIP.Status.PodIP = ""
	if _, err := r.sandboxHealth(context.Background(), noIP); err == nil {
		t.Error("no pod IP: want an error, no request")
	}
}

// recordingCreds remembers the action it was asked for.
type recordingCreds struct{ act string }

func (c *recordingCreds) BearerFor(_ context.Context, _ *vibedv1.VibedApp, _, act string) (string, error) {
	c.act = act
	return "tok-" + act, nil
}

func TestHTTPAgentStatusAsksWithAStatusToken(t *testing.T) {
	var gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(runneragent.StatusResponse{State: runneragent.StateRunning})
	}))
	defer srv.Close()

	creds := &recordingCreds{}
	st, err := HTTPAgentStatus{Creds: creds}.Status(context.Background(), strings.TrimPrefix(srv.URL, "http://"), readySandboxApp("s"))
	if err != nil || st.State != runneragent.StateRunning {
		t.Fatalf("got %+v, %v", st, err)
	}
	if creds.act != sandboxauth.ActStatus || gotAuth != "Bearer tok-status" || gotPath != runneragent.PathStatus {
		t.Errorf("act %q, Authorization %q, path %q; want a status-only token on /status", creds.act, gotAuth, gotPath)
	}
}
