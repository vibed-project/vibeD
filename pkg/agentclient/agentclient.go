// Package agentclient lets out-of-tree runtime backends talk to vibed-agent,
// the control API inside every vibeD sandbox, without copying its protocol.
//
// A backend that reaches its sandboxes through a tunnel (say, a Substrate
// router) passes a dial function; tokens come from
// plugin.RuntimeBackendAgentAuth.Mint. ForApp builds the inject request the
// built-in backends send, so an app starts the same way on every backend.
package agentclient

import (
	"context"
	"net"

	"github.com/vibed-project/vibeD/internal/controller"
	"github.com/vibed-project/vibeD/internal/runneragent"
	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

type (
	// Client calls one agent: Inject, Status, Logs, Stop, Healthz, Info.
	Client = runneragent.Client
	// InjectRequest is the body of POST /inject.
	InjectRequest = runneragent.InjectRequest
	// StatusResponse describes the user process (state, pid, listening).
	StatusResponse = runneragent.StatusResponse
)

// Process states in StatusResponse.State.
const (
	StateIdle    = runneragent.StateIdle
	StateRunning = runneragent.StateRunning
	StateExited  = runneragent.StateExited
	StateFailed  = runneragent.StateFailed
)

// AgentPort is the agent's control port, AppPort the default app port.
const (
	AgentPort = 9000
	AppPort   = 8080
)

// New returns a client whose connections come from dial; bearer is a token
// minted for the action being called ("" for /healthz and /info).
func New(dial func(ctx context.Context) (net.Conn, error), bearer string) *Client {
	return runneragent.NewClientWithDialer(dial, bearer)
}

// NewHTTP returns a client for an agent at a plain URL, e.g.
// "http://10.0.0.7:9000".
func NewHTTP(controlURL, bearer string) *Client {
	return runneragent.NewClient(controlURL, bearer)
}

// ForApp returns the inject request vibeD's built-in backends send for app,
// minus the source: set SourceURL, or Files/BinaryFiles, before sending.
func ForApp(app *vibedv1.VibedApp) InjectRequest {
	command, env := controller.InjectCommandEnv(app)
	return InjectRequest{Command: command, Env: env}
}
