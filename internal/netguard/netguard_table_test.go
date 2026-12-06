package netguard

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"testing"
)

// classifierCase is one address and the verdict each classifier must return.
// strict is IsBlocked (untrusted-facing dials); narrow is IsLinkLocalOrLoopback
// (egress authz / source fetcher, which must keep allowing in-cluster RFC1918).
type classifierCase struct {
	name   string
	ip     string
	strict bool
	narrow bool
}

var classifierCases = []classifierCase{
	// Loopback.
	{"ipv4 loopback", "127.0.0.1", true, true},
	{"ipv4 loopback range end", "127.255.255.254", true, true},
	{"ipv6 loopback", "::1", true, true},
	{"ipv6 loopback long form", "0:0:0:0:0:0:0:1", true, true},

	// Link-local, including every cloud metadata endpoint in 169.254/16.
	{"metadata (AWS/GCP/Azure/OCI)", "169.254.169.254", true, true},
	{"metadata (Scaleway)", "169.254.42.42", true, true},
	{"metadata (Tencent)", "169.254.0.23", true, true},
	{"ipv4 link-local low", "169.254.0.0", true, true},
	{"ipv4 link-local high", "169.254.255.255", true, true},
	{"ipv6 link-local", "fe80::1", true, true},
	{"ipv6 link-local with zone", "fe80::1%eth0", true, true},
	{"ipv6 link-local top of /10", "febf:ffff::1", true, true},
	{"AWS IMDS over IPv6", "fd00:ec2::254", true, true},

	// RFC1918: blocked strictly, allowed by the narrow in-cluster guard.
	{"rfc1918 10/8", "10.0.0.1", true, false},
	{"rfc1918 10/8 top", "10.255.255.255", true, false},
	{"rfc1918 172.16/12 low", "172.16.0.1", true, false},
	{"rfc1918 172.16/12 high", "172.31.255.254", true, false},
	{"rfc1918 192.168/16", "192.168.0.1", true, false},
	{"just outside 172.16/12 below", "172.15.255.255", false, false},
	{"just outside 172.16/12 above", "172.32.0.0", false, false},

	// IPv6 ULA (fc00::/7): strict blocks, narrow allows (in-cluster).
	{"ipv6 ULA fd", "fd12:3456:789a::1", true, false},
	{"ipv6 ULA fc", "fc00::1", true, false},

	// IPv4-mapped IPv6 must classify like the embedded IPv4 address.
	{"mapped loopback", "::ffff:127.0.0.1", true, true},
	{"mapped metadata", "::ffff:169.254.169.254", true, true},
	{"mapped metadata hex form", "::ffff:a9fe:a9fe", true, true},
	{"mapped rfc1918", "::ffff:10.1.2.3", true, false},
	{"mapped unspecified", "::ffff:0.0.0.0", true, true},
	{"mapped public", "::ffff:8.8.8.8", false, false},

	// Unspecified addresses (connect to 0.0.0.0 / :: reaches localhost on Linux).
	{"ipv4 unspecified", "0.0.0.0", true, true},
	{"ipv6 unspecified", "::", true, true},

	// Multicast.
	{"ipv4 multicast", "224.0.0.1", true, true},
	{"ipv4 multicast high", "239.255.255.250", true, true},
	{"ipv6 link-local multicast", "ff02::1", true, true},
	{"ipv6 interface-local multicast", "ff01::1", true, true},
	{"ipv6 global multicast", "ff0e::1", true, true},

	// Public addresses pass both guards.
	{"public ipv4", "8.8.8.8", false, false},
	{"public ipv4 near link-local", "169.253.255.255", false, false},
	{"public ipv4 after link-local", "169.255.0.0", false, false},
	{"public ipv4 near loopback", "128.0.0.1", false, false},
	{"public ipv6", "2606:4700:4700::1111", false, false},
	{"public ipv6 near ULA", "fe00::1", false, false},
}

func TestClassifiers_Table(t *testing.T) {
	for _, c := range classifierCases {
		t.Run(c.name, func(t *testing.T) {
			addr := netip.MustParseAddr(c.ip)
			if got := IsBlocked(addr); got != c.strict {
				t.Errorf("IsBlocked(%s) = %v, want %v", c.ip, got, c.strict)
			}
			if got := IsLinkLocalOrLoopback(addr); got != c.narrow {
				t.Errorf("IsLinkLocalOrLoopback(%s) = %v, want %v", c.ip, got, c.narrow)
			}
		})
	}
}

// Anything blocked by the narrow guard must also be blocked by the strict one:
// the strict set is documented as a superset.
func TestClassifiers_StrictIsSupersetOfNarrow(t *testing.T) {
	for _, c := range classifierCases {
		addr := netip.MustParseAddr(c.ip)
		if IsLinkLocalOrLoopback(addr) && !IsBlocked(addr) {
			t.Errorf("%s (%s): narrow guard blocks but strict guard allows", c.name, c.ip)
		}
	}
}

func TestClassifiers_InvalidAddressFailsClosed(t *testing.T) {
	if !IsBlocked(netip.Addr{}) {
		t.Error("IsBlocked(invalid) = false, want true")
	}
	if !IsLinkLocalOrLoopback(netip.Addr{}) {
		t.Error("IsLinkLocalOrLoopback(invalid) = false, want true")
	}
}

// fakeDNS is an in-process DNS server for a PreferGo *net.Resolver. Records
// are keyed by the first label of the queried name so the resolver's search
// list expansion does not matter. Unknown names get NXDOMAIN.
type fakeDNS map[string][]netip.Addr

func (f fakeDNS) resolver() *net.Resolver {
	return &net.Resolver{
		PreferGo: true,
		Dial: func(context.Context, string, string) (net.Conn, error) {
			client, server := net.Pipe()
			go f.serve(server)
			return client, nil
		},
	}
}

// serve answers length-prefixed (stream) DNS queries on c: net.Pipe is not a
// PacketConn, so the Go resolver speaks the TCP framing over it.
func (f fakeDNS) serve(c net.Conn) {
	defer c.Close()
	for {
		var l [2]byte
		if _, err := io.ReadFull(c, l[:]); err != nil {
			return
		}
		q := make([]byte, binary.BigEndian.Uint16(l[:]))
		if _, err := io.ReadFull(c, q); err != nil {
			return
		}
		resp, ok := f.answer(q)
		if !ok {
			return
		}
		out := binary.BigEndian.AppendUint16(nil, uint16(len(resp)))
		if _, err := c.Write(append(out, resp...)); err != nil {
			return
		}
	}
}

func (f fakeDNS) answer(q []byte) ([]byte, bool) {
	if len(q) < 12 {
		return nil, false
	}
	// Walk the question name.
	i := 12
	var labels []string
	for i < len(q) && q[i] != 0 {
		n := int(q[i])
		if i+1+n > len(q) {
			return nil, false
		}
		labels = append(labels, string(q[i+1:i+1+n]))
		i += 1 + n
	}
	i++ // root label
	if i+4 > len(q) || len(labels) == 0 {
		return nil, false
	}
	qtype := binary.BigEndian.Uint16(q[i:])
	question := q[12 : i+4]

	addrs, known := f[strings.ToLower(labels[0])]
	var answers [][]byte
	for _, a := range addrs {
		switch {
		case qtype == 1 && a.Is4():
			b := a.As4()
			answers = append(answers, b[:])
		case qtype == 28 && a.Is6():
			b := a.As16()
			answers = append(answers, b[:])
		}
	}

	hdr := make([]byte, 12)
	copy(hdr[0:2], q[0:2])  // ID
	flags := uint16(0x8180) // response, RD, RA, NOERROR
	if !known {
		flags |= 3 // NXDOMAIN
	}
	binary.BigEndian.PutUint16(hdr[2:], flags)
	binary.BigEndian.PutUint16(hdr[4:], 1)
	binary.BigEndian.PutUint16(hdr[6:], uint16(len(answers)))
	resp := append(hdr, question...)
	for _, rdata := range answers {
		rr := []byte{0xC0, 0x0C} // pointer to the question name
		rr = binary.BigEndian.AppendUint16(rr, qtype)
		rr = binary.BigEndian.AppendUint16(rr, 1) // IN
		rr = binary.BigEndian.AppendUint32(rr, 60)
		rr = binary.BigEndian.AppendUint16(rr, uint16(len(rdata)))
		resp = append(resp, append(rr, rdata...)...)
	}
	return resp, true
}

func addrs(ss ...string) []netip.Addr {
	out := make([]netip.Addr, 0, len(ss))
	for _, s := range ss {
		out = append(out, netip.MustParseAddr(s))
	}
	return out
}

// TestHostResolves_FakeResolver covers DNS names whose answers land in a
// blocked range (including a rebind-style mix of good and bad answers), for
// both the strict and the narrow host check.
func TestHostResolves_FakeResolver(t *testing.T) {
	dns := fakeDNS{
		"public":       addrs("93.184.216.34", "2606:2800:220:1::1"),
		"metadata":     addrs("169.254.169.254"),
		"imdsv6":       addrs("fd00:ec2::254"),
		"loop4":        addrs("127.0.0.1"),
		"loop6":        addrs("::1"),
		"mapped":       addrs("::ffff:169.254.169.254"),
		"linklocal6":   addrs("fe80::1"),
		"internal":     addrs("10.96.0.10"),
		"ula":          addrs("fd12::10"),
		"zero":         addrs("0.0.0.0"),
		"mixed":        addrs("93.184.216.34", "169.254.169.254"),
		"mixedv6":      addrs("93.184.216.34", "::1"),
		"mixedprivate": addrs("93.184.216.34", "192.168.1.10"),
		"empty":        nil, // NOERROR, no records
	}
	res := dns.resolver()

	cases := []struct {
		host   string
		strict bool
		narrow bool
	}{
		{"public.example.test", false, false},
		{"metadata.example.test", true, true},
		{"imdsv6.example.test", true, true},
		{"loop4.example.test", true, true},
		{"loop6.example.test", true, true},
		{"mapped.example.test", true, true},
		{"linklocal6.example.test", true, true},
		{"internal.example.test", true, false},
		{"ula.example.test", true, false},
		{"zero.example.test", true, true},
		// One bad answer among good ones is enough to block.
		{"mixed.example.test", true, true},
		{"mixedv6.example.test", true, true},
		{"mixedprivate.example.test", true, false},
		// Case-insensitive names resolve the same.
		{"METADATA.example.test", true, true},
	}
	ctx := context.Background()
	for _, c := range cases {
		t.Run(c.host, func(t *testing.T) {
			got, err := HostResolvesToBlocked(ctx, res, c.host)
			if err != nil || got != c.strict {
				t.Errorf("HostResolvesToBlocked(%s) = (%v, %v), want (%v, nil)", c.host, got, err, c.strict)
			}
			got, err = HostResolvesToLinkLocalOrLoopback(ctx, res, c.host)
			if err != nil || got != c.narrow {
				t.Errorf("HostResolvesToLinkLocalOrLoopback(%s) = (%v, %v), want (%v, nil)", c.host, got, err, c.narrow)
			}
		})
	}

	// Resolution failures are surfaced (not swallowed as "allowed") so the
	// caller picks its own failure mode.
	for _, host := range []string{"nxdomain.example.test", "empty.example.test"} {
		t.Run(host, func(t *testing.T) {
			got, err := HostResolvesToBlocked(ctx, res, host)
			if err == nil {
				t.Fatalf("HostResolvesToBlocked(%s) = (%v, nil), want an error", host, got)
			}
			var dnsErr *net.DNSError
			if !errors.As(err, &dnsErr) {
				t.Errorf("error %v is not a *net.DNSError", err)
			}
			if got {
				t.Errorf("blocked = true alongside an error; want false")
			}
		})
	}
}

// TestHostResolves_LiteralsSkipDNS: IP literals (including IPv6 and mapped
// forms) are classified directly; the resolver must never be consulted.
func TestHostResolves_LiteralsSkipDNS(t *testing.T) {
	res := &net.Resolver{
		PreferGo: true,
		Dial: func(context.Context, string, string) (net.Conn, error) {
			t.Error("resolver dialed for an IP literal")
			return nil, errors.New("no DNS in this test")
		},
	}
	ctx := context.Background()
	for _, c := range classifierCases {
		t.Run(c.name, func(t *testing.T) {
			got, err := HostResolvesToBlocked(ctx, res, c.ip)
			if err != nil || got != c.strict {
				t.Errorf("HostResolvesToBlocked(%s) = (%v, %v), want (%v, nil)", c.ip, got, err, c.strict)
			}
			got, err = HostResolvesToLinkLocalOrLoopback(ctx, res, c.ip)
			if err != nil || got != c.narrow {
				t.Errorf("HostResolvesToLinkLocalOrLoopback(%s) = (%v, %v), want (%v, nil)", c.ip, got, err, c.narrow)
			}
		})
	}
}
