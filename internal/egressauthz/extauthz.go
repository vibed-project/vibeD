package egressauthz

import (
	"context"
	"net/http"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"
	typev3 "github.com/envoyproxy/go-control-plane/envoy/type/v3"
	"google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc/codes"
)

// UpstreamHeader carries the vetted "ip:port" from ext_authz to Envoy's
// ORIGINAL_DST cluster (original_dst_lb_config.http_header_name). Envoy
// connects to exactly this address, never to its own DNS answer.
const UpstreamHeader = "x-vibed-egress-upstream"

// InspectHeader marks an allowed CONNECT that the gateway must route to its
// TLS-inspection listener. ext_authz sets it (and clear_route_cache re-routes
// the request), and removes any client-sent copy on every other decision.
const InspectHeader = "x-vibed-inspect"

// HopContextKey/HopInspect: the gateway's TLS-inspection routes set this
// ext_authz context extension (per-route config, not client-controllable),
// so Check knows the request is the decrypted inner request.
const (
	HopContextKey = "hop"
	HopInspect    = "inspect"
)

// ExtAuthz implements Envoy's ext_authz v3 gRPC service on top of Decider.
// It fails closed: anything it cannot parse is denied, and Envoy is
// configured with failure_mode_allow=false so an unreachable ExtAuthz denies
// too.
type ExtAuthz struct {
	authv3.UnimplementedAuthorizationServer
	D *Decider
	// Creds, when set, adds the app's declared credentials on the
	// TLS-inspected hop.
	Creds *CredentialInjector
}

// Check answers one CONNECT or plain-HTTP forward request.
func (s *ExtAuthz) Check(ctx context.Context, req *authv3.CheckRequest) (*authv3.CheckResponse, error) {
	attrs := req.GetAttributes()
	src := attrs.GetSource().GetAddress().GetSocketAddress().GetAddress()
	h := attrs.GetRequest().GetHttp()
	connect := h.GetMethod() == http.MethodConnect

	if src == "" {
		return denied(ReasonBadAuthority), nil
	}
	var d Decision
	inner := attrs.GetContextExtensions()[HopContextKey] == HopInspect
	if inner {
		// Source comes from the PROXY protocol header the gateway itself
		// wrote on its internal hop, i.e. the original sandbox pod IP.
		d = s.D.DecideInspected(ctx, src, h.GetHost())
	} else {
		d = s.D.Decide(ctx, src, h.GetHost(), connect)
	}
	if !d.Allow {
		return denied(d.Reason), nil
	}
	ok := &authv3.OkHttpResponse{Headers: []*corev3.HeaderValueOption{setHeader(UpstreamHeader, d.Upstream)}}
	if inner && s.Creds != nil {
		host, _, _ := splitAuthority(h.GetHost(), false)
		creds, err := s.Creds.Headers(ctx, s.D.policy(ctx, src), host)
		if err != nil {
			return denied(ReasonCredentialUnavailable), nil
		}
		ok.Headers = append(ok.Headers, creds...)
	}
	if d.Inspect {
		ok.Headers = append(ok.Headers, setHeader(InspectHeader, "1"))
	} else {
		ok.HeadersToRemove = []string{InspectHeader}
	}
	return &authv3.CheckResponse{
		Status:       &status.Status{Code: int32(codes.OK)},
		HttpResponse: &authv3.CheckResponse_OkResponse{OkResponse: ok},
	}, nil
}

func setHeader(k, v string) *corev3.HeaderValueOption {
	return &corev3.HeaderValueOption{
		Header:       &corev3.HeaderValue{Key: k, Value: v},
		AppendAction: corev3.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD,
	}
}

func denied(reason string) *authv3.CheckResponse {
	return &authv3.CheckResponse{
		Status: &status.Status{Code: int32(codes.PermissionDenied), Message: reason},
		HttpResponse: &authv3.CheckResponse_DeniedResponse{DeniedResponse: &authv3.DeniedHttpResponse{
			Status: &typev3.HttpStatus{Code: typev3.StatusCode_Forbidden},
			Headers: []*corev3.HeaderValueOption{{
				Header:       &corev3.HeaderValue{Key: "content-type", Value: "application/json"},
				AppendAction: corev3.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD,
			}},
			Body: `{"error":"egress_denied","reason":"` + reason + `"}`,
		}},
	}
}
