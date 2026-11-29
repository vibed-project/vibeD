package egressauthz

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"

	"github.com/vibed-project/vibeD/internal/egresscreds"
	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// ReasonCredentialUnavailable: the app declared a credential for this host
// that the gateway won't (disallowed reference) or can't (resolve failure)
// supply. The request is refused rather than sent without it, so the
// failure is visible instead of surfacing as a confusing 401 upstream.
const ReasonCredentialUnavailable = "credential_unavailable"

// CredentialInjector adds an app's declared credentials to its requests on
// the TLS-inspected hop. It re-checks every credential against the operator
// policy on each use (a VibedApp may have been written directly, bypassing
// the deploy API's checks), resolves the reference through vibeD's secret
// schemes at request time, and never logs or stores a value outside its
// short in-memory cache.
type CredentialInjector struct {
	Policy  egresscreds.Policy
	Resolve func(ctx context.Context, ref string) (string, error)
	// TTL bounds how long a resolved value is reused (default 60s), so a
	// rotated secret takes effect quickly without a lookup per request.
	TTL    time.Duration
	Logger *slog.Logger
	Now    func() time.Time

	mu    sync.Mutex
	cache map[string]cachedValue
}

type cachedValue struct {
	v   string
	exp time.Time
}

// Headers returns the header overwrites for app's request to host, or an
// error if any credential declared for host can't be supplied.
func (ci *CredentialInjector) Headers(ctx context.Context, pol Policy, host string) ([]*corev3.HeaderValueOption, error) {
	var out []*corev3.HeaderValueOption
	for _, c := range pol.Credentials {
		if normalizeHost(c.Host) != host {
			continue
		}
		if err := ci.Policy.Validate([]vibedv1.EgressCredential{c}, pol.AllowedHosts); err != nil {
			ci.audit(pol.App, host, c, "refused", err)
			return nil, err
		}
		v, err := ci.value(ctx, c.ValueFrom)
		if err != nil {
			ci.audit(pol.App, host, c, "unavailable", err)
			return nil, err
		}
		hv, err := egresscreds.Render(c.Format, v)
		if err != nil {
			ci.audit(pol.App, host, c, "refused", err)
			return nil, err
		}
		out = append(out, &corev3.HeaderValueOption{
			Header:       &corev3.HeaderValue{Key: http.CanonicalHeaderKey(c.Header), Value: hv},
			AppendAction: corev3.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD,
		})
		ci.audit(pol.App, host, c, "injected", nil)
	}
	return out, nil
}

func (ci *CredentialInjector) value(ctx context.Context, ref string) (string, error) {
	now := time.Now()
	if ci.Now != nil {
		now = ci.Now()
	}
	ttl := ci.TTL
	if ttl <= 0 {
		ttl = time.Minute
	}
	ci.mu.Lock()
	if cv, ok := ci.cache[ref]; ok && now.Before(cv.exp) {
		ci.mu.Unlock()
		return cv.v, nil
	}
	ci.mu.Unlock()

	rctx, cancel := context.WithTimeout(ctx, 2*time.Second) // inside ext_authz's own 2s budget
	defer cancel()
	v, err := ci.Resolve(rctx, ref)
	if err != nil {
		return "", err
	}
	ci.mu.Lock()
	if ci.cache == nil {
		ci.cache = map[string]cachedValue{}
	}
	ci.cache[ref] = cachedValue{v: v, exp: now.Add(ttl)}
	ci.mu.Unlock()
	return v, nil
}

// audit logs one event per credential use: who, where, which credential,
// what happened. Never the value, never the reference's resolved content.
func (ci *CredentialInjector) audit(app, host string, c vibedv1.EgressCredential, outcome string, err error) {
	l := ci.Logger
	if l == nil {
		l = slog.Default()
	}
	attrs := []any{"audit", "egress_credential", "app", app, "host", host, "credential", c.Name, "header", c.Header, "outcome", outcome}
	if err != nil {
		l.Warn("egress credential "+outcome, append(attrs, "error", err.Error())...)
		return
	}
	l.Info("egress credential "+outcome, attrs...)
}
