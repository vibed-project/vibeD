package egressauthz

import (
	"context"
	"testing"

	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"
	"google.golang.org/grpc/codes"

	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

type policyResolver map[string]Policy

func (p policyResolver) AllowedFor(ctx context.Context, src string) ([]string, bool) {
	pol, ok := p[src]
	return pol.AllowedHosts, ok
}
func (p policyResolver) PolicyFor(_ context.Context, src string) (Policy, bool) {
	pol, ok := p[src]
	return pol, ok
}

const (
	appWithCreds = "10.1.0.5" // declared credentials for api.example.com
	appNoCreds   = "10.1.0.6" // same allow-list, no credentials
)

func inspectDecider() *Decider {
	d := testDecider(false)
	d.Resolver = policyResolver{
		appWithCreds: {AllowedHosts: []string{"api.example.com", "meta.example.com"}, InspectHosts: []string{"api.example.com", "meta.example.com"}},
		appNoCreds:   {AllowedHosts: []string{"api.example.com"}},
	}
	return d
}

func TestDecideInspectIsPerApp(t *testing.T) {
	d := inspectDecider()
	ctx := context.Background()
	if got := d.Decide(ctx, appWithCreds, "api.example.com:443", true); !got.Allow || !got.Inspect {
		t.Fatalf("declaring app must be inspected: %+v", got)
	}
	if got := d.Decide(ctx, appNoCreds, "api.example.com:443", true); !got.Allow || got.Inspect {
		t.Fatalf("other apps' traffic to the same host must stay a blind tunnel: %+v", got)
	}
	// Only CONNECT on 443 is inspected; plain HTTP never is.
	if got := d.Decide(ctx, appWithCreds, "api.example.com", false); !got.Allow || got.Inspect {
		t.Fatalf("plain HTTP must not be marked for inspection: %+v", got)
	}
	// Inspection never overrides a deny (metadata rebind).
	if got := d.Decide(ctx, appWithCreds, "meta.example.com:443", true); got.Allow || got.Inspect {
		t.Fatalf("blocked address must stay denied: %+v", got)
	}
}

func TestDecideInspected(t *testing.T) {
	d := inspectDecider()
	ctx := context.Background()
	for _, tc := range []struct {
		name, src, host string
		want            Decision
	}{
		{"declared host", appWithCreds, "api.example.com", Decision{Allow: true, Upstream: "93.184.216.34:443"}},
		{"declared host with :443", appWithCreds, "api.example.com:443", Decision{Allow: true, Upstream: "93.184.216.34:443"}},
		{"app without credentials", appNoCreds, "api.example.com", Decision{Reason: ReasonNotInspected}},
		{"unknown source", "10.9.9.9", "api.example.com", Decision{Reason: ReasonNotAllowed}},
		{"other port", appWithCreds, "api.example.com:8443", Decision{Reason: ReasonBadPort}},
		{"metadata still blocked", appWithCreds, "meta.example.com", Decision{Reason: ReasonBlockedAddress}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := d.DecideInspected(ctx, tc.src, tc.host); got != tc.want {
				t.Fatalf("DecideInspected = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func inspectHop(req *authv3.CheckRequest) *authv3.CheckRequest {
	req.Attributes.ContextExtensions = map[string]string{HopContextKey: HopInspect}
	return req
}

func TestExtAuthzInspectHeaders(t *testing.T) {
	s := &ExtAuthz{D: inspectDecider()}
	ctx := context.Background()

	r, _ := s.Check(ctx, checkReq(appWithCreds, "CONNECT", "api.example.com:443"))
	if !hasHeader(r, InspectHeader, "1") {
		t.Fatalf("declaring app's CONNECT must carry %s", InspectHeader)
	}

	// Any other allow strips a client-sent copy, so it can't force inspection.
	r, _ = s.Check(ctx, checkReq(appNoCreds, "CONNECT", "api.example.com:443"))
	if hasHeader(r, InspectHeader, "1") || !removes(r, InspectHeader) {
		t.Fatalf("non-inspected allow must remove %s: %v", InspectHeader, r.GetOkResponse())
	}

	// Inner hop: re-pinned, and denied for an app that didn't declare the host.
	r, _ = s.Check(ctx, inspectHop(checkReq(appWithCreds, "GET", "api.example.com")))
	if r.GetStatus().GetCode() != int32(codes.OK) || !hasHeader(r, UpstreamHeader, "93.184.216.34:443") {
		t.Fatalf("inner hop allow: %v", r)
	}
	r, _ = s.Check(ctx, inspectHop(checkReq(appNoCreds, "GET", "api.example.com")))
	if r.GetStatus().GetMessage() != ReasonNotInspected {
		t.Fatalf("inner hop for undeclared app: %v", r.GetStatus())
	}
}

func hasHeader(r *authv3.CheckResponse, k, v string) bool {
	for _, h := range r.GetOkResponse().GetHeaders() {
		if h.GetHeader().GetKey() == k && h.GetHeader().GetValue() == v {
			return true
		}
	}
	return false
}

func removes(r *authv3.CheckResponse, k string) bool {
	for _, h := range r.GetOkResponse().GetHeadersToRemove() {
		if h == k {
			return true
		}
	}
	return false
}

func TestInspectHostsOf(t *testing.T) {
	app := &vibedv1.VibedApp{Spec: vibedv1.VibedAppSpec{Egress: vibedv1.Egress{
		AllowedHosts: []string{"api.example.com", "*.svc.example.com"},
		Credentials: []vibedv1.EgressCredential{
			{Name: "a", Host: "API.example.com."},
			{Name: "b", Host: "api.example.com"},     // duplicate
			{Name: "c", Host: "not-allowed.example"}, // not allow-listed: ignored
			{Name: "d", Host: "x.svc.example.com"},   // allowed via wildcard
		},
	}}}
	got := InspectHostsOf(app)
	if len(got) != 2 || got[0] != "api.example.com" || got[1] != "x.svc.example.com" {
		t.Fatalf("InspectHostsOf = %v", got)
	}
}
