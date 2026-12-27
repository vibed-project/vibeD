package controller

// Health of apps on the built-in agent-sandbox backend: vibed-agent's
// GET /status says whether the app's process runs and accepts connections.

import (
	"context"
	"errors"
	"fmt"
	"net"

	"github.com/vibed-project/vibeD/internal/runneragent"
	"github.com/vibed-project/vibeD/internal/sandboxauth"
	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// Reasons for an unavailable agent-sandbox app, besides ReasonAgentUnreachable,
// which the Ready condition uses too.
const (
	ReasonProcessExited = "ProcessExited"
	ReasonProcessFailed = "ProcessFailed"
	ReasonNotListening  = "NotListening"
	ReasonNoProcess     = "NoProcess"
)

// AgentStatusReader asks the vibed-agent at target ("host:port") serving app
// for the state of the app's process.
type AgentStatusReader interface {
	Status(ctx context.Context, target string, app *vibedv1.VibedApp) (*runneragent.StatusResponse, error)
}

// HTTPAgentStatus reads GET /status with a credential for the status action
// only.
type HTTPAgentStatus struct {
	Creds AgentCredentials
}

// Status implements AgentStatusReader.
func (h HTTPAgentStatus) Status(ctx context.Context, target string, app *vibedv1.VibedApp) (*runneragent.StatusResponse, error) {
	var bearer string
	if h.Creds != nil {
		// Like inject: an address that isn't exactly one live pod of the
		// app's sandbox gets no request.
		b, err := h.Creds.BearerFor(ctx, app, target, sandboxauth.ActStatus)
		if err != nil {
			return nil, err
		}
		bearer = b
	}
	return runneragent.NewClient("http://"+target, bearer).Status(ctx)
}

var _ AgentStatusReader = HTTPAgentStatus{}

// sandboxHealth checks an app on the built-in backend.
func (r *Reconciler) sandboxHealth(ctx context.Context, app *vibedv1.VibedApp) (AppHealth, error) {
	target := agentTarget(builtinBackend{r}, app)
	if target == "" {
		return AppHealth{}, errors.New("the app has no pod address")
	}
	st, err := r.AgentStatus.Status(ctx, target, app)
	if err != nil {
		var nerr net.Error
		if errors.As(err, &nerr) {
			return AppHealth{Reason: ReasonAgentUnreachable, Message: fmt.Sprintf("the sandbox does not answer: %v", err)}, nil
		}
		return AppHealth{}, err
	}
	return agentStatusHealth(st), nil
}

// agentStatusHealth maps the agent's answer to health. The controller doesn't
// restart the process: a redeploy does.
func agentStatusHealth(st *runneragent.StatusResponse) AppHealth {
	switch st.State {
	case runneragent.StateRunning:
		// Agents that predate the field don't report it: trust the process.
		if st.Listening != nil && !*st.Listening {
			return AppHealth{Reason: ReasonNotListening, Message: fmt.Sprintf("the app's process runs but does not accept connections on port %d", st.AppPort)}
		}
		return AppHealth{OK: true}
	case runneragent.StateExited:
		return AppHealth{Reason: ReasonProcessExited, Message: "the app's process exited; redeploy to start it again"}
	case runneragent.StateFailed:
		msg := "the app's process failed"
		if st.ExitCode != nil {
			msg = fmt.Sprintf("the app's process exited with code %d", *st.ExitCode)
		}
		if st.Error != "" {
			msg += ": " + st.Error
		}
		return AppHealth{Reason: ReasonProcessFailed, Message: msg + "; redeploy to start it again"}
	case runneragent.StateIdle:
		return AppHealth{Reason: ReasonNoProcess, Message: "no app process runs in the sandbox"}
	}
	return AppHealth{Reason: ReasonHealthCheckFailed, Message: fmt.Sprintf("the sandbox reports an unknown state %q", st.State)}
}
