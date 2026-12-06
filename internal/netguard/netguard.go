// Package netguard classifies IP addresses that an egress path facing
// untrusted input must never dial directly — the cloud metadata endpoint
// (169.254.169.254), loopback, link-local, and private/internal ranges — and
// helps enforce that at resolve/connect time. Name-based allow-lists cannot,
// because a permitted hostname can resolve (or be rebound) to a blocked
// address; checking the resolved IP closes that gap.
package netguard

import (
	"context"
	"net"
	"net/netip"
)

// IsBlocked reports whether addr is in a range that must not be dialed from an
// untrusted-facing egress path:
//
//   - loopback (127.0.0.0/8, ::1)
//   - link-local unicast (169.254.0.0/16 — including the 169.254.169.254 cloud
//     metadata endpoint — and IPv6 fe80::/10)
//   - link-local / interface-local / any multicast
//   - private / RFC1918 and IPv6 ULA (fc00::/7, via netip.Addr.IsPrivate)
//   - the unspecified address (0.0.0.0, ::)
//   - shared address space / CGNAT (100.64.0.0/10, which holds Alibaba Cloud's
//     metadata endpoint 100.100.100.200), benchmarking (198.18.0.0/15) and the
//     reserved 240.0.0.0/4 block (including 255.255.255.255)
//   - every address IsLinkLocalOrLoopback denies (e.g. AWS IMDS over IPv6)
//
// IPv4-mapped IPv6 addresses are normalized first, so ::ffff:169.254.169.254 is
// classified the same as 169.254.169.254, and an IPv4 address embedded in a
// NAT64, IPv4-compatible or 6to4 IPv6 address is classified as itself (see
// embeddedIPv4). An invalid address is treated as blocked — it is never safe to
// dial something we could not parse.
func IsBlocked(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	addr = addr.Unmap()
	if v4, ok := embeddedIPv4(addr); ok && IsBlocked(v4) {
		return true
	}
	return addr.IsLoopback() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsInterfaceLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsPrivate() ||
		addr.IsUnspecified() ||
		inAny(addr, strictOnlyV4) ||
		isKnownMetadata(addr)
}

// strictOnlyV4 are IPv4 ranges IsBlocked denies on top of the netip
// predicates. They are not in IsLinkLocalOrLoopback because a cluster may use
// CGNAT space for pod or service addresses.
var strictOnlyV4 = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"), // shared address space (RFC 6598)
	netip.MustParsePrefix("198.18.0.0/15"), // benchmarking (RFC 2544)
	netip.MustParsePrefix("240.0.0.0/4"),   // reserved, incl. limited broadcast
}

// knownMetadata are single cloud metadata endpoints that live in ranges
// IsLinkLocalOrLoopback otherwise allows. Single hosts, not ranges, so denying
// them does not touch legitimate cluster traffic.
var knownMetadata = []netip.Addr{
	netip.MustParseAddr("fd00:ec2::254"),   // AWS IMDS over IPv6 (ULA)
	netip.MustParseAddr("100.100.100.200"), // Alibaba Cloud metadata (CGNAT)
}

func isKnownMetadata(addr netip.Addr) bool {
	addr = addr.WithZone("")
	for _, m := range knownMetadata {
		if addr == m {
			return true
		}
	}
	return false
}

func inAny(addr netip.Addr, prefixes []netip.Prefix) bool {
	for _, p := range prefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

var (
	nat64WellKnown = netip.MustParsePrefix("64:ff9b::/96")   // RFC 6052
	nat64LocalUse  = netip.MustParsePrefix("64:ff9b:1::/48") // RFC 8215
	ipv4Compatible = netip.MustParsePrefix("::/96")          // deprecated, RFC 4291
	sixToFour      = netip.MustParsePrefix("2002::/16")      // RFC 3056
)

// embeddedIPv4 returns the IPv4 address carried inside an IPv6 address that
// translation or tunnelling can deliver to that IPv4 host: NAT64 (the
// well-known /96 and the local-use /48 prefix, RFC 6052 layout), the deprecated
// IPv4-compatible form (::a.b.c.d) and 6to4 (2002:aabb:ccdd::/48). Without
// this, 64:ff9b::a9fe:a9fe would reach 169.254.169.254 through a NAT64 gateway
// while the classifier only saw an ordinary global IPv6 address. :: and ::1 are
// not treated as IPv4-compatible; the callers classify them directly.
func embeddedIPv4(addr netip.Addr) (netip.Addr, bool) {
	if !addr.Is6() {
		return netip.Addr{}, false
	}
	addr = addr.WithZone("")
	b := addr.As16()
	switch {
	case nat64WellKnown.Contains(addr):
		return netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}), true
	case nat64LocalUse.Contains(addr):
		// A /48 prefix puts the IPv4 address in bits 48-63 and 72-87; bits
		// 64-71 (byte 8) are the reserved "u" octet.
		return netip.AddrFrom4([4]byte{b[6], b[7], b[9], b[10]}), true
	case ipv4Compatible.Contains(addr):
		if addr.IsUnspecified() || addr.IsLoopback() {
			return netip.Addr{}, false
		}
		return netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}), true
	case sixToFour.Contains(addr):
		return netip.AddrFrom4([4]byte{b[2], b[3], b[4], b[5]}), true
	}
	return netip.Addr{}, false
}

// IsLinkLocalOrLoopback reports whether addr is loopback, link-local (including
// the 169.254.169.254 metadata endpoint and IPv6 fe80::/10), the unspecified
// address, multicast, or a known cloud metadata endpoint reachable via an
// otherwise-allowed range (AWS IMDS over IPv6 in ULA, Alibaba Cloud's
// 100.100.100.200 in CGNAT space) — ranges that are NEVER a
// legitimate egress destination. Unlike IsBlocked it deliberately does NOT
// include private/RFC1918 or IPv6 ULA generally, which are valid in-cluster
// service addresses (e.g. an in-cluster source store the egress authz must keep
// allowing). Use this where blanket private-range denial would break legitimate
// internal traffic; use IsBlocked for an untrusted-facing dial where nothing
// internal is a valid target. An IPv4 address embedded in a NAT64,
// IPv4-compatible or 6to4 address is classified as itself.
func IsLinkLocalOrLoopback(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	addr = addr.Unmap()
	if v4, ok := embeddedIPv4(addr); ok && IsLinkLocalOrLoopback(v4) {
		return true
	}
	return addr.IsLoopback() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsInterfaceLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() ||
		isKnownMetadata(addr)
}

// hostResolvesTo reports whether host resolves to at least one address that
// blocked() classifies as off-limits. A literal IP is checked directly; a
// hostname is resolved with res (nil → net.DefaultResolver). One matching answer
// is enough — an attacker's resolver can return a mix of a good and a bad IP
// hoping the connector picks the latter. A resolution error is returned so the
// caller can choose its own failure mode.
func hostResolvesTo(ctx context.Context, res *net.Resolver, host string, blocked func(netip.Addr) bool) (bool, error) {
	if addr, err := netip.ParseAddr(host); err == nil {
		return blocked(addr), nil
	}
	if res == nil {
		res = net.DefaultResolver
	}
	addrs, err := res.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return false, err
	}
	for _, a := range addrs {
		if blocked(a) {
			return true, nil
		}
	}
	return false, nil
}

// HostResolvesToBlocked reports whether host resolves to any IsBlocked address
// (the strict set, including private/RFC1918). For an untrusted-facing dial.
func HostResolvesToBlocked(ctx context.Context, res *net.Resolver, host string) (bool, error) {
	return hostResolvesTo(ctx, res, host, IsBlocked)
}

// HostResolvesToLinkLocalOrLoopback reports whether host resolves to any
// IsLinkLocalOrLoopback address — the metadata/loopback ranges that are never a
// valid egress target — WITHOUT denying legitimate private/in-cluster
// addresses. Used by the egress authz, which must keep allowing in-cluster
// system hosts (their ClusterIPs are RFC1918) while still refusing a rebind to
// the cloud metadata endpoint.
func HostResolvesToLinkLocalOrLoopback(ctx context.Context, res *net.Resolver, host string) (bool, error) {
	return hostResolvesTo(ctx, res, host, IsLinkLocalOrLoopback)
}
