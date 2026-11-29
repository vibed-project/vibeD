package egressauthz

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"

	"github.com/vibed-project/vibeD/internal/egresscreds"
	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

const secret = "sk-live-0123456789"

func credDecider(creds ...vibedv1.EgressCredential) *Decider {
	d := testDecider(false)
	d.Resolver = policyResolver{
		appWithCreds: {
			App: "vibed-apps/a", AllowedHosts: []string{"api.example.com"}, InspectHosts: []string{"api.example.com"},
			Credentials: creds,
		},
	}
	return d
}

func injector(logs *bytes.Buffer, resolves *int) *CredentialInjector {
	return &CredentialInjector{
		Policy: egresscreds.Policy{Enabled: true, AllowedRefs: []string{"file:/etc/vibed/egress-secrets/"}, HasScheme: func(s string) bool { return s == "file" || s == "env" }},
		Resolve: func(_ context.Context, ref string) (string, error) {
			*resolves++
			if ref == "file:/etc/vibed/egress-secrets/openai" {
				return secret, nil
			}
			if ref == "file:/etc/vibed/egress-secrets/crlf" {
				return "x\r\nX-Injected: 1", nil
			}
			return "", errors.New("no such secret")
		},
		Logger: slog.New(slog.NewTextHandler(logs, nil)),
	}
}

var openai = vibedv1.EgressCredential{Name: "openai", Host: "api.example.com", Header: "authorization", Format: "Bearer {{value}}", ValueFrom: "file:/etc/vibed/egress-secrets/openai"}

func TestInnerHopInjectsCredential(t *testing.T) {
	var logs bytes.Buffer
	n := 0
	s := &ExtAuthz{D: credDecider(openai), Creds: injector(&logs, &n)}
	r, _ := s.Check(context.Background(), inspectHop(checkReq(appWithCreds, "GET", "api.example.com")))
	if r.GetStatus().GetCode() != int32(codes.OK) {
		t.Fatalf("status %v", r.GetStatus())
	}
	if !hasHeader(r, "Authorization", "Bearer "+secret) {
		t.Fatalf("credential header missing: %v", r.GetOkResponse().GetHeaders())
	}
	if !strings.Contains(logs.String(), "outcome=injected") || !strings.Contains(logs.String(), "credential=openai") {
		t.Fatalf("missing audit event: %s", logs.String())
	}
	if strings.Contains(logs.String(), secret) {
		t.Fatal("the secret value leaked into the audit log")
	}
	// Cached: a second request within TTL doesn't resolve again.
	_, _ = s.Check(context.Background(), inspectHop(checkReq(appWithCreds, "GET", "api.example.com")))
	if n != 1 {
		t.Fatalf("resolved %d times, want 1 (cache)", n)
	}
}

func TestOuterHopNeverInjects(t *testing.T) {
	var logs bytes.Buffer
	n := 0
	s := &ExtAuthz{D: credDecider(openai), Creds: injector(&logs, &n)}
	r, _ := s.Check(context.Background(), checkReq(appWithCreds, "CONNECT", "api.example.com:443"))
	for _, h := range r.GetOkResponse().GetHeaders() {
		if strings.Contains(h.GetHeader().GetValue(), secret) {
			t.Fatal("a secret must never be attached to the CONNECT (blind) hop")
		}
	}
	if n != 0 {
		t.Fatal("outer hop must not resolve secrets")
	}
}

func TestInnerHopRefusesBadCredentials(t *testing.T) {
	for _, tc := range []struct {
		name string
		c    vibedv1.EgressCredential
	}{
		{"reference outside allowedRefs (written directly to the VibedApp)", vibedv1.EgressCredential{Name: "sa", Host: "api.example.com", Header: "Authorization", ValueFrom: "file:/var/run/secrets/kubernetes.io/serviceaccount/token"}},
		{"traversal", vibedv1.EgressCredential{Name: "t", Host: "api.example.com", Header: "Authorization", ValueFrom: "file:/etc/vibed/egress-secrets/../../../etc/shadow"}},
		{"literal value", vibedv1.EgressCredential{Name: "l", Host: "api.example.com", Header: "Authorization", ValueFrom: "sk-literal"}},
		{"resolve failure", vibedv1.EgressCredential{Name: "m", Host: "api.example.com", Header: "Authorization", ValueFrom: "file:/etc/vibed/egress-secrets/missing"}},
		{"value would inject headers", vibedv1.EgressCredential{Name: "c", Host: "api.example.com", Header: "Authorization", ValueFrom: "file:/etc/vibed/egress-secrets/crlf"}},
		{"forbidden header", vibedv1.EgressCredential{Name: "h", Host: "api.example.com", Header: "Host", ValueFrom: "file:/etc/vibed/egress-secrets/openai"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			n := 0
			s := &ExtAuthz{D: credDecider(tc.c), Creds: injector(&logs, &n)}
			r, _ := s.Check(context.Background(), inspectHop(checkReq(appWithCreds, "GET", "api.example.com")))
			if r.GetStatus().GetMessage() != ReasonCredentialUnavailable {
				t.Fatalf("want %s, got %v / %v", ReasonCredentialUnavailable, r.GetStatus(), r.GetOkResponse())
			}
			if !strings.Contains(logs.String(), "egress credential") {
				t.Fatalf("refusal not audited: %s", logs.String())
			}
		})
	}
}

func TestCredentialCacheExpires(t *testing.T) {
	var logs bytes.Buffer
	n := 0
	now := time.Unix(1_000_000, 0)
	ci := injector(&logs, &n)
	ci.Now = func() time.Time { return now }
	pol := Policy{App: "a", AllowedHosts: []string{"api.example.com"}, Credentials: []vibedv1.EgressCredential{openai}}
	_, _ = ci.Headers(context.Background(), pol, "api.example.com")
	now = now.Add(61 * time.Second)
	_, _ = ci.Headers(context.Background(), pol, "api.example.com")
	if n != 2 {
		t.Fatalf("resolved %d times, want 2 after TTL", n)
	}
	// Credentials for other hosts are not added.
	h, _ := ci.Headers(context.Background(), pol, "other.example.com")
	if len(h) != 0 {
		t.Fatalf("credential added for another host: %v", h)
	}
}
