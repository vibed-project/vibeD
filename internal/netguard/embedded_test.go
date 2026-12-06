package netguard

import (
	"net/netip"
	"testing"
)

// Addresses that reach a forbidden IPv4 host through CGNAT space, a cloud
// metadata host outside link-local, or IPv4 embedded in an IPv6 address
// (NAT64, IPv4-compatible, 6to4). Each row says what both classifiers must
// decide: strict = IsBlocked, narrow = IsLinkLocalOrLoopback.
func TestEmbeddedAndCGNAT(t *testing.T) {
	cases := []struct {
		ip             string
		strict, narrow bool
	}{
		// Alibaba Cloud metadata lives in CGNAT space, not link-local.
		{"100.100.100.200", true, true},
		// The rest of CGNAT: strict only (clusters may use it for pods).
		{"100.64.0.1", true, false},
		{"100.127.255.254", true, false},
		{"100.63.255.255", false, false}, // just below 100.64.0.0/10
		{"100.128.0.0", false, false},    // just above
		// Benchmarking and reserved space: strict only.
		{"198.18.0.1", true, false},
		{"198.19.255.255", true, false},
		{"240.0.0.1", true, false},
		{"255.255.255.255", true, false},

		// NAT64 well-known prefix (RFC 6052).
		{"64:ff9b::a9fe:a9fe", true, true},   // 169.254.169.254
		{"64:ff9b::7f00:1", true, true},      // 127.0.0.1
		{"64:ff9b::6464:64c8", true, true},   // 100.100.100.200
		{"64:ff9b::a00:1", true, false},      // 10.0.0.1: private, strict only
		{"64:ff9b::808:808", false, false},   // 8.8.8.8 via DNS64 stays allowed
		{"64:ff9b::5db8:d822", false, false}, // 93.184.216.34
		// NAT64 local-use /48 (RFC 8215): IPv4 in bytes 6-7 and 9-10.
		{"64:ff9b:1:a9fe:a9:fe00::", true, true},
		{"64:ff9b:1:808:8:800::", false, false}, // 8.8.8.8
		// IPv4-compatible (deprecated).
		{"::a9fe:a9fe", true, true},
		{"::7f00:1", true, true},
		{"::808:808", false, false},
		// 6to4.
		{"2002:a9fe:a9fe::1", true, true},
		{"2002:7f00:1::", true, true},
		{"2002:c0a8:101::1", true, false}, // 192.168.1.1: private, strict only
		{"2002:808:808::1", false, false},
		// Zones must not hide an embedded address.
		{"64:ff9b::a9fe:a9fe%eth0", true, true},
		// :: and ::1 are classified directly, not as IPv4-compatible.
		{"::", true, true},
		{"::1", true, true},
		// AWS IMDS over IPv6 stays denied by both.
		{"fd00:ec2::254", true, true},
		// Ordinary public IPv6 stays allowed.
		{"2606:4700:4700::1111", false, false},
	}
	for _, c := range cases {
		addr := netip.MustParseAddr(c.ip)
		if got := IsBlocked(addr); got != c.strict {
			t.Errorf("IsBlocked(%s) = %v, want %v", c.ip, got, c.strict)
		}
		if got := IsLinkLocalOrLoopback(addr); got != c.narrow {
			t.Errorf("IsLinkLocalOrLoopback(%s) = %v, want %v", c.ip, got, c.narrow)
		}
		// The strict set must always include the narrow one.
		if IsLinkLocalOrLoopback(addr) && !IsBlocked(addr) {
			t.Errorf("%s: denied by IsLinkLocalOrLoopback but allowed by IsBlocked", c.ip)
		}
	}
}

func TestEmbeddedIPv4(t *testing.T) {
	cases := []struct {
		ip, want string // want "" = no embedded address
	}{
		{"64:ff9b::a9fe:a9fe", "169.254.169.254"},
		{"64:ff9b:1:a9fe:a9:fe00::", "169.254.169.254"},
		{"::a9fe:a9fe", "169.254.169.254"},
		{"2002:a9fe:a9fe::", "169.254.169.254"},
		{"::", ""},
		{"::1", ""},
		{"2606:4700:4700::1111", ""},
		{"169.254.169.254", ""},
	}
	for _, c := range cases {
		got, ok := embeddedIPv4(netip.MustParseAddr(c.ip))
		switch {
		case c.want == "" && ok:
			t.Errorf("embeddedIPv4(%s) = %s, want none", c.ip, got)
		case c.want != "" && (!ok || got != netip.MustParseAddr(c.want)):
			t.Errorf("embeddedIPv4(%s) = (%s, %v), want %s", c.ip, got, ok, c.want)
		}
	}
}
