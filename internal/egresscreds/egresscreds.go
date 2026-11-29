// Package egresscreds holds the rules for egress credentials (secrets the
// egress gateway adds to an app's requests to a declared host). The deploy
// service checks them early, so a bad credential fails the deploy with a
// clear error; the gateway checks them again on every use, because a
// VibedApp can also be written directly and the gateway is the real gate.
package egresscreds

import (
	"errors"
	"fmt"
	"net/http"
	"path"
	"strings"

	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// ValueToken is where the secret goes in Format.
const ValueToken = "{{value}}"

// Policy is the operator's configuration.
type Policy struct {
	// Enabled turns the feature on (engine=envoy with inspection).
	Enabled bool
	// AllowedRefs are valueFrom prefixes apps may reference, e.g.
	// "openbao:kv/data/apps/" or "file:/etc/vibed/egress-secrets/". Empty
	// means no reference is allowed: every credential is refused.
	AllowedRefs []string
	// HasScheme reports whether a secret scheme is registered. Literal values
	// (no or unknown scheme) are never accepted.
	HasScheme func(scheme string) bool
}

// Errors callers can match on.
var (
	ErrDisabled   = errors.New("egress credentials are not enabled on this vibeD")
	ErrRefDenied  = errors.New("credential reference is not allowed by egressControl.credentials.allowedRefs")
	ErrBadRef     = errors.New("invalid credential reference")
	ErrBadHeader  = errors.New("invalid credential header")
	ErrBadFormat  = errors.New("invalid credential format")
	ErrBadHost    = errors.New("invalid credential host")
	ErrBadValue   = errors.New("resolved credential value is not a valid header value")
	ErrDuplicated = errors.New("duplicate credential")
)

// forbiddenHeaders can't be set by a credential: they are hop-by-hop,
// framing, routing, or the gateway's own.
var forbiddenHeaders = map[string]bool{
	"host": true, "connection": true, "content-length": true, "transfer-encoding": true,
	"te": true, "trailer": true, "upgrade": true, "keep-alive": true,
	"proxy-authorization": true, "proxy-authenticate": true, "proxy-connection": true,
	"expect": true,
}

// CheckRef validates a valueFrom against the policy.
func (p Policy) CheckRef(ref string) error {
	scheme, rest, ok := strings.Cut(ref, ":")
	if !ok || scheme == "" || rest == "" {
		return fmt.Errorf("%w %q: want <scheme>:<reference>", ErrBadRef, ref)
	}
	if p.HasScheme == nil || !p.HasScheme(scheme) {
		return fmt.Errorf("%w %q: secret scheme %q is not available", ErrBadRef, ref, scheme)
	}
	// No traversal tricks against a path-shaped allow-list prefix
	// ("file:/etc/vibed/egress-secrets/../../var/run/...").
	if strings.Contains(rest, "..") || strings.ContainsAny(rest, "\x00\r\n") || strings.Contains(rest, "//") {
		return fmt.Errorf("%w %q", ErrBadRef, ref)
	}
	if scheme == "file" && path.Clean(rest) != rest {
		return fmt.Errorf("%w %q: file reference must be a clean absolute path", ErrBadRef, ref)
	}
	for _, prefix := range p.AllowedRefs {
		if prefix != "" && strings.HasPrefix(ref, prefix) {
			return nil
		}
	}
	return fmt.Errorf("%w: %q", ErrRefDenied, ref)
}

// Validate checks every credential of an app spec. allowedHosts is the app's
// egress allow-list: a credential host must be on it exactly (no wildcard).
func (p Policy) Validate(creds []vibedv1.EgressCredential, allowedHosts []string) error {
	if len(creds) == 0 {
		return nil
	}
	if !p.Enabled {
		return ErrDisabled
	}
	names := map[string]bool{}
	headers := map[string]bool{}
	for _, c := range creds {
		if names[c.Name] {
			return fmt.Errorf("%w name %q", ErrDuplicated, c.Name)
		}
		names[c.Name] = true
		if err := CheckHost(c.Host, allowedHosts); err != nil {
			return fmt.Errorf("credential %q: %w", c.Name, err)
		}
		if err := CheckHeader(c.Header); err != nil {
			return fmt.Errorf("credential %q: %w", c.Name, err)
		}
		hk := strings.ToLower(c.Host) + "\x00" + http.CanonicalHeaderKey(c.Header)
		if headers[hk] {
			return fmt.Errorf("%w header %q for host %q", ErrDuplicated, c.Header, c.Host)
		}
		headers[hk] = true
		if err := CheckFormat(c.Format); err != nil {
			return fmt.Errorf("credential %q: %w", c.Name, err)
		}
		if err := p.CheckRef(c.ValueFrom); err != nil {
			return fmt.Errorf("credential %q: %w", c.Name, err)
		}
	}
	return nil
}

// CheckHost: exact lowercase hostname, no wildcard or port, allow-listed.
func CheckHost(host string, allowedHosts []string) error {
	if host == "" || host != strings.ToLower(host) || strings.ContainsAny(host, "*:/ @") {
		return fmt.Errorf("%w %q: want an exact lowercase hostname", ErrBadHost, host)
	}
	for _, a := range allowedHosts {
		if strings.ToLower(strings.TrimSpace(a)) == host {
			return nil
		}
	}
	return fmt.Errorf("%w %q: must also be listed exactly in the egress allowed hosts", ErrBadHost, host)
}

// CheckHeader: a token, not hop-by-hop/framing, not the gateway's own.
func CheckHeader(h string) error {
	l := strings.ToLower(h)
	if h == "" || len(h) > 64 || forbiddenHeaders[l] || strings.HasPrefix(l, "x-vibed-") || strings.HasPrefix(l, "x-envoy-") || strings.HasPrefix(l, ":") {
		return fmt.Errorf("%w %q", ErrBadHeader, h)
	}
	for _, r := range h {
		if !(r == '-' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return fmt.Errorf("%w %q", ErrBadHeader, h)
		}
	}
	return nil
}

// CheckFormat: at most one ValueToken, no control characters.
func CheckFormat(f string) error {
	if strings.Count(f, ValueToken) > 1 || strings.ContainsAny(f, "\x00\r\n") || len(f) > 256 {
		return fmt.Errorf("%w %q", ErrBadFormat, f)
	}
	if f != "" && !strings.Contains(f, ValueToken) {
		return fmt.Errorf("%w %q: must contain %s", ErrBadFormat, f, ValueToken)
	}
	return nil
}

// Render builds the header value. A value that would break the header
// (control characters) is refused rather than sanitized.
func Render(format, value string) (string, error) {
	for _, r := range value {
		if r < 0x20 && r != '\t' || r == 0x7f {
			return "", ErrBadValue
		}
	}
	if value == "" {
		return "", ErrBadValue
	}
	if format == "" {
		return value, nil
	}
	return strings.Replace(format, ValueToken, value, 1), nil
}

// Placeholder is the opaque value an app gets in PlaceholderEnv. It carries
// no secret: the gateway overwrites the declared header with the real value
// on the declared host whatever the app sends, so the placeholder is only
// there for client libraries that refuse to start without an API key.
func Placeholder(credName string) string {
	return "vibed-egress-credential-" + credName
}
