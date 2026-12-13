package controller

import (
	"context"
	"fmt"
	"time"

	"github.com/vibed-project/vibeD/internal/runneragent"
	"github.com/vibed-project/vibeD/internal/sandboxauth"
	"github.com/vibed-project/vibeD/internal/tarball"
	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// TemplateEntrypoint is the per-template launcher every runner image ships at
// a fixed path (see templates/*/entrypoint.sh). The agent runs it after
// extracting the source, so the controller doesn't need to know each
// template's start command — it just hands the agent this path.
const TemplateEntrypoint = "/etc/vibed/entrypoint.sh"

// SourceResolver turns a stored source reference (spec.source.tarballRef)
// into a URL the agent can fetch now. Satisfied by tarball.Resolver; see
// Reconciler.Sources.
type SourceResolver = tarball.Resolver

// withFetchURL returns app with spec.source.tarballRef resolved to a fetch
// URL: a deep copy when the URL differs, app itself otherwise. The stored
// object is never modified, so a time-limited URL is never persisted.
func (r *Reconciler) withFetchURL(ctx context.Context, app *vibedv1.VibedApp) (*vibedv1.VibedApp, error) {
	ref := app.Spec.Source.TarballRef
	if ref == "" || r.Sources == nil {
		return app, nil
	}
	u, err := r.Sources.FetchURL(ctx, ref)
	if err != nil {
		return nil, fmt.Errorf("resolve source: %w", err)
	}
	if u == ref {
		return app, nil
	}
	cp := app.DeepCopy()
	cp.Spec.Source.TarballRef = u
	return cp, nil
}

// HTTPInjector is the production Injector. It POSTs the VibedApp's source
// (spec.source.tarballRef) to the bound sandbox's vibed-agent so the agent
// pulls the tarball into /workspace and starts the user process.
type HTTPInjector struct {
	// Creds supplies the bearer value for each call: a per-sandbox token for
	// jwt pods, the shared legacy token otherwise. Nil sends no header.
	Creds   AgentCredentials
	Timeout time.Duration
}

// NewHTTPInjector returns an injector with a sensible default timeout. The
// timeout is generous because /inject does a synchronous tarball download +
// process start inside the sandbox.
func NewHTTPInjector(creds AgentCredentials) *HTTPInjector {
	return &HTTPInjector{Creds: creds, Timeout: 60 * time.Second}
}

func (i *HTTPInjector) Inject(ctx context.Context, target string, app *vibedv1.VibedApp) (bool, error) {
	if app.Spec.Source.TarballRef == "" {
		return false, fmt.Errorf("inject: spec.source.tarballRef is empty (only tarball sources are supported)")
	}
	timeout := i.Timeout
	if timeout == 0 {
		timeout = 60 * time.Second
	}
	ictx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	command, env := InjectCommandEnv(app)

	var bearer string
	if i.Creds != nil {
		// Resolved before anything is sent: an address that doesn't map to
		// exactly one live pod of this app's sandbox gets no request at all.
		b, err := i.Creds.BearerFor(ictx, app, target, sandboxauth.ActInject)
		if err != nil {
			return false, fmt.Errorf("inject: %w", err)
		}
		bearer = b
	}
	c := runneragent.NewClient("http://"+target, bearer)
	status, err := c.Inject(ictx, runneragent.InjectRequest{
		SourceURL: app.Spec.Source.TarballRef,
		Command:   command,
		Env:       env,
	})
	if err != nil {
		return false, err
	}
	return status.State == runneragent.StateRunning, nil
}

// compile-time check.
var _ Injector = (*HTTPInjector)(nil)

// InjectCommandEnv is the command and environment vibeD starts an app with:
// spec.runtime.entrypoint (via sh -c) or the template's entrypoint, and the
// app's env including egress-credential placeholders. Exported to backends
// through pkg/agentclient.
func InjectCommandEnv(app *vibedv1.VibedApp) ([]string, map[string]string) {
	command := []string{TemplateEntrypoint}
	if ep := app.Spec.Runtime.Entrypoint; ep != "" {
		command = []string{"sh", "-c", ep}
	}
	env := map[string]string{}
	for _, e := range appEnv(app) {
		env[e.Name] = e.Value
	}
	return command, env
}
