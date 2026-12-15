package egressauthz

import (
	"context"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"strings"

	"github.com/vibed-project/vibeD/internal/netguard"
)

// Deny reasons, logged and returned to the client in the 403 body. Stable
// strings: operators grep for them.
const (
	ReasonNotAllowed     = "host_not_allowed"
	ReasonBadPort        = "port_not_allowed"
	ReasonBadAuthority   = "bad_authority"
	ReasonBlockedAddress = "resolves_to_blocked_range"
	ReasonResolveFailed  = "resolve_failed"
	// ReasonNotInspected: a request arrived on the gateway's TLS-inspection
	// hop for a host this app did not declare credentials for.
	ReasonNotInspected = "host_not_inspected"
)

// inspectPort is the only port whose CONNECT tunnels are TLS-terminated.
const inspectPort = 443

// Decider is the egress decision used by the Envoy gateway. Unlike the Squid
// path, where Squid resolves DNS and enforces its own dst ACLs after the
// name-based check, the Envoy gateway connects to exactly the address the
// Decider returns. So the Decider resolves the host, drops every address in a
// forbidden range, and pins the connection to one that is left: a DNS rebind
// between check and connect cannot change where the bytes go.
type Decider struct {
	Resolver    Resolver
	SystemHosts []string

	// SafePorts are the destination ports a plain-HTTP forward request may use
	// (Squid's Safe_ports). TLSPorts are the ports a CONNECT tunnel may use
	// (Squid's SSL_ports).
	SafePorts map[int]bool
	TLSPorts  map[int]bool

	// DenyPrivate also refuses RFC1918 / ULA destinations. Set in production
	// (source pulled from S3), unset when the in-cluster "served" source store
	// must be reachable. Same switch as the Squid chart's to_private ACL.
	DenyPrivate bool

	// Lookup resolves a hostname. nil uses net.DefaultResolver.
	Lookup func(ctx context.Context, host string) ([]netip.Addr, error)

	Logger *slog.Logger
}

// Decision is the result of one egress check.
type Decision struct {
	Allow  bool
	Reason string // set when Allow is false
	// Upstream is the vetted "ip:port" the gateway must connect to.
	Upstream string
	// Inspect is set on an allowed CONNECT that the gateway must
	// TLS-terminate (the app declared credentials for the host).
	Inspect bool
}

// Decide checks whether the sandbox at src may open a connection to authority
// ("host:port"). connect is true for a CONNECT tunnel; for a plain-HTTP
// forward request without a port, 80 is assumed.
func (d *Decider) Decide(ctx context.Context, src, authority string, connect bool) Decision {
	host, port, ok := splitAuthority(authority, connect)
	if !ok {
		return d.deny(src, authority, ReasonBadAuthority)
	}
	ports := d.SafePorts
	if connect {
		ports = d.TLSPorts
	}
	if !ports[port] {
		return d.deny(src, authority, ReasonBadPort)
	}

	lookup := ctx
	if Match(d.SystemHosts, host) {
		lookup = withoutJobWait(ctx)
	}
	pol := d.policy(lookup, src)
	if !Authorize(d.SystemHosts, pol.AllowedHosts, host) {
		return d.deny(src, authority, ReasonNotAllowed)
	}
	dec := d.pin(ctx, src, authority, host, port)
	dec.Inspect = dec.Allow && connect && port == inspectPort && contains(pol.InspectHosts, host)
	return dec
}

// DecideInspected checks a request on the TLS-inspection hop: the decrypted
// request's Host must be a host this app declared credentials for (and is
// still allowed to reach). The connection is re-pinned, so the inner hop
// doesn't trust anything the outer hop decided.
func (d *Decider) DecideInspected(ctx context.Context, src, hostHeader string) Decision {
	host, port, ok := splitAuthority(hostHeader, false)
	if !ok {
		return d.deny(src, hostHeader, ReasonBadAuthority)
	}
	if port == 80 { // Host header without a port on an HTTPS request
		port = inspectPort
	}
	if port != inspectPort {
		return d.deny(src, hostHeader, ReasonBadPort)
	}
	pol := d.policy(ctx, src)
	if !Authorize(d.SystemHosts, pol.AllowedHosts, host) {
		return d.deny(src, hostHeader, ReasonNotAllowed)
	}
	if !contains(pol.InspectHosts, host) {
		return d.deny(src, hostHeader, ReasonNotInspected)
	}
	return d.pin(ctx, src, hostHeader, host, port)
}

func (d *Decider) policy(ctx context.Context, src string) Policy {
	if pr, ok := d.Resolver.(PolicyResolver); ok {
		p, _ := pr.PolicyFor(ctx, src)
		return p
	}
	hosts, _ := d.Resolver.AllowedFor(ctx, src)
	return Policy{AllowedHosts: hosts}
}

// pin resolves host and returns the first address outside the forbidden
// ranges.
func (d *Decider) pin(ctx context.Context, src, authority, host string, port int) Decision {
	addrs, err := d.lookup(ctx, host)
	if err != nil || len(addrs) == 0 {
		return d.deny(src, authority, ReasonResolveFailed)
	}
	for _, a := range addrs {
		if d.forbidden(a) {
			continue
		}
		return Decision{Allow: true, Upstream: net.JoinHostPort(a.Unmap().String(), strconv.Itoa(port))}
	}
	return d.deny(src, authority, ReasonBlockedAddress)
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// forbidden mirrors the Squid chart's dst ACLs: metadata, link-local and
// loopback always; private ranges only when DenyPrivate.
func (d *Decider) forbidden(a netip.Addr) bool {
	if netguard.IsLinkLocalOrLoopback(a) {
		return true
	}
	return d.DenyPrivate && netguard.IsBlocked(a)
}

func (d *Decider) lookup(ctx context.Context, host string) ([]netip.Addr, error) {
	if a, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{a}, nil
	}
	if d.Lookup != nil {
		return d.Lookup(ctx, host)
	}
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

func (d *Decider) deny(src, authority, reason string) Decision {
	if d.Logger != nil {
		d.Logger.Info("egress denied", "src", src, "authority", authority, "reason", reason)
	}
	return Decision{Reason: reason}
}

// splitAuthority parses "host:port", "[v6]:port" or (plain HTTP only) a bare
// host. The host is normalized like the allow-list matcher expects.
func splitAuthority(authority string, connect bool) (string, int, bool) {
	authority = strings.TrimSpace(authority)
	if authority == "" {
		return "", 0, false
	}
	host, portStr, err := net.SplitHostPort(authority)
	if err != nil {
		if connect {
			return "", 0, false // CONNECT must name a port
		}
		host, portStr = authority, "80"
		if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
			host = host[1 : len(host)-1]
		}
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return "", 0, false
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "" || strings.ContainsAny(host, "/@ ") {
		return "", 0, false
	}
	return host, port, true
}

// ParsePorts parses a comma-separated port list ("80,443").
func ParsePorts(csv string) (map[int]bool, error) {
	out := map[int]bool{}
	for _, p := range strings.Split(csv, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		n, err := strconv.Atoi(p)
		if err != nil || n <= 0 || n > 65535 {
			return nil, &net.AddrError{Err: "invalid port", Addr: p}
		}
		out[n] = true
	}
	return out, nil
}
