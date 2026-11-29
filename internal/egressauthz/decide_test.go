package egressauthz

import (
	"context"
	"errors"
	"net/netip"
	"testing"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"
	"google.golang.org/grpc/codes"
)

type mapResolver map[string][]string

func (m mapResolver) AllowedFor(_ context.Context, src string) ([]string, bool) {
	h, ok := m[src]
	return h, ok
}

func testDecider(denyPrivate bool) *Decider {
	dns := map[string][]netip.Addr{
		"api.example.com":      {netip.MustParseAddr("93.184.216.34")},
		"mixed.example.com":    {netip.MustParseAddr("169.254.169.254"), netip.MustParseAddr("93.184.216.35")},
		"meta.example.com":     {netip.MustParseAddr("169.254.169.254")},
		"imds6.example.com":    {netip.MustParseAddr("fd00:ec2::254")},
		"loop.example.com":     {netip.MustParseAddr("127.0.0.1")},
		"mapped.example.com":   {netip.MustParseAddr("::ffff:169.254.169.254")},
		"internal.example.com": {netip.MustParseAddr("10.0.0.7")},
		"store.vibed.svc":      {netip.MustParseAddr("10.96.0.10")},
		"v6.example.com":       {netip.MustParseAddr("2606:2800:220:1::1")},
	}
	return &Decider{
		Resolver: mapResolver{"10.1.0.5": {
			"api.example.com", "mixed.example.com", "meta.example.com", "imds6.example.com",
			"loop.example.com", "mapped.example.com", "internal.example.com", "v6.example.com",
			"nxdomain.example.com", "93.184.216.34", "169.254.169.254",
		}},
		SystemHosts: []string{"store.vibed.svc"},
		SafePorts:   map[int]bool{80: true, 443: true},
		TLSPorts:    map[int]bool{443: true},
		DenyPrivate: denyPrivate,
		Lookup: func(_ context.Context, h string) ([]netip.Addr, error) {
			if a, ok := dns[h]; ok {
				return a, nil
			}
			return nil, errors.New("nxdomain")
		},
	}
}

func TestDecide(t *testing.T) {
	const pod = "10.1.0.5"
	cases := []struct {
		name        string
		src, auth   string
		connect     bool
		denyPrivate bool
		want        Decision
	}{
		{"connect allowed pins the vetted IP", pod, "api.example.com:443", true, false, Decision{Allow: true, Upstream: "93.184.216.34:443"}},
		{"http without port defaults to 80", pod, "api.example.com", false, false, Decision{Allow: true, Upstream: "93.184.216.34:80"}},
		{"host is case and dot insensitive", pod, "API.Example.COM.:443", true, false, Decision{Allow: true, Upstream: "93.184.216.34:443"}},
		{"not on allow-list", pod, "other.example.com:443", true, false, Decision{Reason: ReasonNotAllowed}},
		{"unknown source pod gets only system hosts", "10.9.9.9", "api.example.com:443", true, false, Decision{Reason: ReasonNotAllowed}},
		{"system host for unknown pod", "10.9.9.9", "store.vibed.svc:80", false, false, Decision{Allow: true, Upstream: "10.96.0.10:80"}},
		{"connect needs a port", pod, "api.example.com", true, false, Decision{Reason: ReasonBadAuthority}},
		{"connect only to TLS ports", pod, "api.example.com:80", true, false, Decision{Reason: ReasonBadPort}},
		{"http port not safe", pod, "api.example.com:8080", false, false, Decision{Reason: ReasonBadPort}},
		{"garbage authority", pod, "api.example.com:99999", true, false, Decision{Reason: ReasonBadAuthority}},
		{"userinfo is not a host", pod, "user@api.example.com:443", true, false, Decision{Reason: ReasonBadAuthority}},
		{"metadata rebind denied", pod, "meta.example.com:443", true, false, Decision{Reason: ReasonBlockedAddress}},
		{"aws imds over ipv6 denied", pod, "imds6.example.com:443", true, false, Decision{Reason: ReasonBlockedAddress}},
		{"mapped metadata denied", pod, "mapped.example.com:443", true, false, Decision{Reason: ReasonBlockedAddress}},
		{"loopback denied", pod, "loop.example.com:443", true, false, Decision{Reason: ReasonBlockedAddress}},
		{"mixed answer skips the bad IP", pod, "mixed.example.com:443", true, false, Decision{Allow: true, Upstream: "93.184.216.35:443"}},
		{"private allowed in served mode", pod, "internal.example.com:443", true, false, Decision{Allow: true, Upstream: "10.0.0.7:443"}},
		{"private denied in production", pod, "internal.example.com:443", true, true, Decision{Reason: ReasonBlockedAddress}},
		{"system host private denied in production", "10.9.9.9", "store.vibed.svc:80", false, true, Decision{Reason: ReasonBlockedAddress}},
		{"resolve failure denies", pod, "nxdomain.example.com:443", true, false, Decision{Reason: ReasonResolveFailed}},
		{"allow-listed literal IP", pod, "93.184.216.34:443", true, false, Decision{Allow: true, Upstream: "93.184.216.34:443"}},
		{"allow-listed metadata literal still denied", pod, "169.254.169.254:80", false, false, Decision{Reason: ReasonBlockedAddress}},
		{"ipv6 upstream is bracketed", pod, "v6.example.com:443", true, false, Decision{Allow: true, Upstream: "[2606:2800:220:1::1]:443"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := testDecider(tc.denyPrivate).Decide(context.Background(), tc.src, tc.auth, tc.connect)
			if got != tc.want {
				t.Fatalf("Decide(%q, %q, connect=%v) = %+v, want %+v", tc.src, tc.auth, tc.connect, got, tc.want)
			}
		})
	}
}

func checkReq(src, method, host string) *authv3.CheckRequest {
	return &authv3.CheckRequest{Attributes: &authv3.AttributeContext{
		Source: &authv3.AttributeContext_Peer{Address: &corev3.Address{Address: &corev3.Address_SocketAddress{
			SocketAddress: &corev3.SocketAddress{Address: src, PortSpecifier: &corev3.SocketAddress_PortValue{PortValue: 40000}},
		}}},
		Request: &authv3.AttributeContext_Request{Http: &authv3.AttributeContext_HttpRequest{Method: method, Host: host}},
	}}
}

func TestExtAuthzCheck(t *testing.T) {
	s := &ExtAuthz{D: testDecider(false)}

	ok, err := s.Check(context.Background(), checkReq("10.1.0.5", "CONNECT", "api.example.com:443"))
	if err != nil {
		t.Fatal(err)
	}
	if ok.GetStatus().GetCode() != int32(codes.OK) {
		t.Fatalf("allowed CONNECT: status %v", ok.GetStatus())
	}
	hdrs := ok.GetOkResponse().GetHeaders()
	if len(hdrs) != 1 || hdrs[0].GetHeader().GetKey() != UpstreamHeader || hdrs[0].GetHeader().GetValue() != "93.184.216.34:443" ||
		hdrs[0].GetAppendAction() != corev3.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD {
		t.Fatalf("allowed CONNECT must overwrite the pin header, got %v", hdrs)
	}

	// Plain HTTP: CONNECT-only port rules don't apply, default port 80.
	ok, _ = s.Check(context.Background(), checkReq("10.1.0.5", "GET", "api.example.com"))
	if got := ok.GetOkResponse().GetHeaders()[0].GetHeader().GetValue(); got != "93.184.216.34:80" {
		t.Fatalf("plain HTTP upstream = %q", got)
	}

	for _, tc := range []struct{ name, src, method, host, reason string }{
		{"denied host", "10.1.0.5", "CONNECT", "other.example.com:443", ReasonNotAllowed},
		{"no source address", "", "CONNECT", "api.example.com:443", ReasonBadAuthority},
		{"metadata", "10.1.0.5", "GET", "meta.example.com", ReasonBlockedAddress},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := s.Check(context.Background(), checkReq(tc.src, tc.method, tc.host))
			if err != nil {
				t.Fatal(err)
			}
			if r.GetStatus().GetCode() != int32(codes.PermissionDenied) || r.GetStatus().GetMessage() != tc.reason {
				t.Fatalf("status = %v, want PermissionDenied/%s", r.GetStatus(), tc.reason)
			}
			if r.GetDeniedResponse().GetStatus().GetCode() != 403 {
				t.Fatalf("denied response code = %v", r.GetDeniedResponse().GetStatus())
			}
			if r.GetOkResponse() != nil {
				t.Fatal("denied response must not carry an upstream pin")
			}
		})
	}
}

func TestParsePorts(t *testing.T) {
	p, err := ParsePorts(" 80, 443 ,8080")
	if err != nil || !p[80] || !p[443] || !p[8080] || len(p) != 3 {
		t.Fatalf("ParsePorts = %v, %v", p, err)
	}
	for _, bad := range []string{"0", "x", "70000"} {
		if _, err := ParsePorts(bad); err == nil {
			t.Fatalf("ParsePorts(%q) accepted", bad)
		}
	}
}
