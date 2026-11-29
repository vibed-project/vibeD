package egresscreds

import (
	"errors"
	"testing"

	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

func pol(refs ...string) Policy {
	return Policy{Enabled: true, AllowedRefs: refs, HasScheme: func(s string) bool { return s == "file" || s == "env" || s == "openbao" }}
}

func TestCheckRef(t *testing.T) {
	p := pol("file:/etc/vibed/egress-secrets/", "openbao:kv/data/apps/")
	for _, ok := range []string{
		"file:/etc/vibed/egress-secrets/openai",
		"openbao:kv/data/apps/foo#token",
	} {
		if err := p.CheckRef(ok); err != nil {
			t.Errorf("CheckRef(%q) = %v, want ok", ok, err)
		}
	}
	for _, tc := range []struct {
		ref  string
		want error
	}{
		{"file:/etc/vibed/egress-secrets/../../../var/run/secrets/kubernetes.io/serviceaccount/token", ErrBadRef},
		{"file:/etc/vibed/egress-secrets//openai", ErrBadRef},
		{"file:/etc/vibed/egress-secrets/./openai", ErrBadRef},
		{"file:/var/run/secrets/kubernetes.io/serviceaccount/token", ErrRefDenied},
		{"env:AWS_SECRET_ACCESS_KEY", ErrRefDenied},
		{"openbao:kv/data/other/foo", ErrRefDenied},
		{"sk-live-literal-secret", ErrBadRef}, // no scheme: a literal is never accepted
		{"vault:kv/data/apps/foo", ErrBadRef}, // scheme not registered here
		{"file:", ErrBadRef},
		{"file:/etc/vibed/egress-secrets/a\nb", ErrBadRef},
	} {
		if err := p.CheckRef(tc.ref); !errors.Is(err, tc.want) {
			t.Errorf("CheckRef(%q) = %v, want %v", tc.ref, err, tc.want)
		}
	}
	// No allowedRefs => nothing is allowed.
	if err := pol().CheckRef("file:/etc/vibed/egress-secrets/openai"); !errors.Is(err, ErrRefDenied) {
		t.Fatalf("empty allowedRefs must refuse everything, got %v", err)
	}
}

func cred(mod func(*vibedv1.EgressCredential)) vibedv1.EgressCredential {
	c := vibedv1.EgressCredential{Name: "openai", Host: "api.openai.com", Header: "Authorization", Format: "Bearer {{value}}", ValueFrom: "file:/etc/vibed/egress-secrets/openai"}
	if mod != nil {
		mod(&c)
	}
	return c
}

func TestValidate(t *testing.T) {
	p := pol("file:/etc/vibed/egress-secrets/")
	allowed := []string{"api.openai.com", "*.example.com"}
	if err := p.Validate([]vibedv1.EgressCredential{cred(nil)}, allowed); err != nil {
		t.Fatalf("valid credential rejected: %v", err)
	}
	if err := p.Validate(nil, nil); err != nil {
		t.Fatalf("no credentials must always validate: %v", err)
	}
	bad := []struct {
		name  string
		creds []vibedv1.EgressCredential
		pol   Policy
		want  error
	}{
		{"disabled", []vibedv1.EgressCredential{cred(nil)}, Policy{}, ErrDisabled},
		{"host not allow-listed", []vibedv1.EgressCredential{cred(func(c *vibedv1.EgressCredential) { c.Host = "evil.com" })}, p, ErrBadHost},
		{"wildcard-only host", []vibedv1.EgressCredential{cred(func(c *vibedv1.EgressCredential) { c.Host = "a.example.com" })}, p, ErrBadHost},
		{"host with port", []vibedv1.EgressCredential{cred(func(c *vibedv1.EgressCredential) { c.Host = "api.openai.com:443" })}, p, ErrBadHost},
		{"host header", []vibedv1.EgressCredential{cred(func(c *vibedv1.EgressCredential) { c.Header = "Host" })}, p, ErrBadHeader},
		{"framing header", []vibedv1.EgressCredential{cred(func(c *vibedv1.EgressCredential) { c.Header = "Transfer-Encoding" })}, p, ErrBadHeader},
		{"gateway header", []vibedv1.EgressCredential{cred(func(c *vibedv1.EgressCredential) { c.Header = "X-Vibed-Egress-Upstream" })}, p, ErrBadHeader},
		{"envoy header", []vibedv1.EgressCredential{cred(func(c *vibedv1.EgressCredential) { c.Header = "x-envoy-original-dst-host" })}, p, ErrBadHeader},
		{"header injection", []vibedv1.EgressCredential{cred(func(c *vibedv1.EgressCredential) { c.Header = "X-A\r\nX-B" })}, p, ErrBadHeader},
		{"format two tokens", []vibedv1.EgressCredential{cred(func(c *vibedv1.EgressCredential) { c.Format = "{{value}}{{value}}" })}, p, ErrBadFormat},
		{"format without token", []vibedv1.EgressCredential{cred(func(c *vibedv1.EgressCredential) { c.Format = "Bearer" })}, p, ErrBadFormat},
		{"format newline", []vibedv1.EgressCredential{cred(func(c *vibedv1.EgressCredential) { c.Format = "Bearer {{value}}\r\nX: y" })}, p, ErrBadFormat},
		{"ref denied", []vibedv1.EgressCredential{cred(func(c *vibedv1.EgressCredential) { c.ValueFrom = "env:HOME" })}, p, ErrRefDenied},
		{"duplicate name", []vibedv1.EgressCredential{cred(nil), cred(func(c *vibedv1.EgressCredential) { c.Header = "X-Api-Key" })}, p, ErrDuplicated},
		{"duplicate header per host", []vibedv1.EgressCredential{cred(nil), cred(func(c *vibedv1.EgressCredential) { c.Name = "b"; c.Header = "authorization" })}, p, ErrDuplicated},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.pol.Validate(tc.creds, allowed); !errors.Is(err, tc.want) {
				t.Fatalf("Validate = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestRender(t *testing.T) {
	if v, err := Render("Bearer {{value}}", "sk-123"); err != nil || v != "Bearer sk-123" {
		t.Fatalf("Render = %q, %v", v, err)
	}
	if v, err := Render("", "sk-123"); err != nil || v != "sk-123" {
		t.Fatalf("bare Render = %q, %v", v, err)
	}
	// A value containing the token is substituted once, not re-expanded.
	if v, _ := Render("Bearer {{value}}", "{{value}}"); v != "Bearer {{value}}" {
		t.Fatalf("Render re-expanded: %q", v)
	}
	for _, bad := range []string{"", "a\r\nX-Injected: 1", "a\nb", "a\x00b", "a\x7fb"} {
		if _, err := Render("Bearer {{value}}", bad); !errors.Is(err, ErrBadValue) {
			t.Errorf("Render(%q) = %v, want ErrBadValue", bad, err)
		}
	}
}
