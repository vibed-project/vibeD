// Package egressxds builds and serves the Envoy egress gateway's
// configuration over xDS (ADS). vibed-egress-authz runs the server; Envoy
// boots with only a bootstrap that points at it.
//
// The config is generated, not templated, because hosts that need TLS
// termination (egress credential injection) come and go with VibedApps:
// each needs its own route and, later, its own SNI filter chain and leaf
// certificate. With no such hosts the generated config is exactly the
// static Envoy config the chart shipped before (passthrough CONNECT and
// plain-HTTP forward proxying, every request decided by ext_authz, and the
// connection pinned to the IP ext_authz vetted).
package egressxds

import (
	"sort"
	"time"

	accesslogv3 "github.com/envoyproxy/go-control-plane/envoy/config/accesslog/v3"
	clusterv3 "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	mutationv3 "github.com/envoyproxy/go-control-plane/envoy/config/common/mutation_rules/v3"
	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	listenerv3 "github.com/envoyproxy/go-control-plane/envoy/config/listener/v3"
	routev3 "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	streamv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/access_loggers/stream/v3"
	extauthzv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/ext_authz/v3"
	headermutationv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/header_mutation/v3"
	routerv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/router/v3"
	upstreamcodecv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/upstream_codec/v3"
	hcmv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/http_connection_manager/v3"
	upstreamhttpv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/upstreams/http/v3"
	matcherv3 "github.com/envoyproxy/go-control-plane/envoy/type/matcher/v3"
	typev3 "github.com/envoyproxy/go-control-plane/envoy/type/v3"
	"github.com/envoyproxy/go-control-plane/pkg/cache/types"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// Resource names. The bootstrap (chart) defines AuthzCluster statically, so
// ext_authz keeps working while xDS is (re)connecting.
const (
	ListenerName  = "egress"
	RouteName     = "egress"
	PinnedCluster = "egress_pinned"
	AuthzCluster  = "authz"

	// InspectListener is the internal listener inspected CONNECT tunnels
	// are terminated into; InspectInternalCluster reaches it.
	InspectListener        = "inspect"
	InspectInternalCluster = "inspect_internal"

	// InspectHeader / HopContextKey / HopInspect must match egressauthz.
	InspectHeader = "x-vibed-inspect"
	HopContextKey = "hop"
	HopInspect    = "inspect"

	// UpstreamHeader must match egressauthz.UpstreamHeader: ext_authz sets
	// it, ORIGINAL_DST reads it, the upstream filter strips it.
	UpstreamHeader = "x-vibed-egress-upstream"
)

// Config is the input to Build.
type Config struct {
	// ListenPort is the proxy port sandboxes use as HTTP(S)_PROXY.
	ListenPort uint32

	// Inspect are the hosts some app declared egress credentials for. The
	// gateway TLS-terminates an app's CONNECT to one of them only when
	// ext_authz says so for that app (InspectHeader); everyone else's
	// traffic to the same host stays a blind tunnel.
	Inspect []InspectHost

	// UpstreamCAFile verifies the real destination on the inspected path.
	// Empty uses the gateway image's system bundle.
	UpstreamCAFile string
}

// InspectHost is one TLS-terminated destination and the leaf certificate the
// gateway presents for it.
type InspectHost struct {
	Host    string
	CertPEM []byte
	KeyPEM  []byte
}

// DefaultUpstreamCAFile is the system bundle in the distroless Envoy image.
const DefaultUpstreamCAFile = "/etc/ssl/certs/ca-certificates.crt"

// Resources is one consistent set of xDS resources.
type Resources struct {
	Listeners []types.Resource
	Routes    []types.Resource
	Clusters  []types.Resource
	Secrets   []types.Resource
}

// Build generates the gateway config.
func Build(c Config) Resources {
	hosts := append([]InspectHost(nil), c.Inspect...)
	sort.Slice(hosts, func(i, j int) bool { return hosts[i].Host < hosts[j].Host })
	r := Resources{
		Listeners: []types.Resource{egressListener(c)},
		Routes:    []types.Resource{egressRoutes(len(hosts) > 0)},
		Clusters:  []types.Resource{pinnedCluster()},
	}
	if len(hosts) == 0 {
		return r
	}
	caFile := c.UpstreamCAFile
	if caFile == "" {
		caFile = DefaultUpstreamCAFile
	}
	r.Listeners = append(r.Listeners, inspectListener(hosts))
	r.Clusters = append(r.Clusters, inspectInternalCluster())
	for _, h := range hosts {
		r.Clusters = append(r.Clusters, inspectUpstreamCluster(h.Host, caFile))
		r.Secrets = append(r.Secrets, leafSecret(h))
	}
	return r
}

func egressListener(c Config) *listenerv3.Listener {
	hcm := &hcmv3.HttpConnectionManager{
		StatPrefix: "egress",
		// ext_authz sees the sandbox pod IP as the source, and client-sent
		// x-envoy-* headers are not trusted.
		UseRemoteAddress: wrapperspb.Bool(true),
		// Don't leak the sandbox IP to destinations.
		SkipXffAppend:       true,
		UpgradeConfigs:      []*hcmv3.HttpConnectionManager_UpgradeConfig{{UpgradeType: "CONNECT"}},
		HttpProtocolOptions: &corev3.Http1ProtocolOptions{AllowAbsoluteUrl: wrapperspb.Bool(true)},
		AccessLog:           stdoutAccessLog(),
		RouteSpecifier: &hcmv3.HttpConnectionManager_Rds{Rds: &hcmv3.Rds{
			RouteConfigName: RouteName,
			ConfigSource:    adsSource(),
		}},
		HttpFilters: []*hcmv3.HttpFilter{
			{
				Name:       "envoy.filters.http.ext_authz",
				ConfigType: &hcmv3.HttpFilter_TypedConfig{TypedConfig: mustAny(extAuthz(true))},
			},
			routerFilter(),
		},
	}
	return &listenerv3.Listener{
		Name: ListenerName,
		Address: &corev3.Address{Address: &corev3.Address_SocketAddress{SocketAddress: &corev3.SocketAddress{
			Address:       "0.0.0.0",
			PortSpecifier: &corev3.SocketAddress_PortValue{PortValue: c.ListenPort},
		}}},
		FilterChains: []*listenerv3.FilterChain{{
			Filters: []*listenerv3.Filter{{
				Name:       "envoy.filters.network.http_connection_manager",
				ConfigType: &listenerv3.Filter_TypedConfig{TypedConfig: mustAny(hcm)},
			}},
		}},
	}
}

func egressRoutes(inspect bool) *routev3.RouteConfiguration {
	var routes []*routev3.Route
	if inspect {
		// ext_authz sets InspectHeader (and strips any client copy) and
		// clears the route cache, so this match is ext_authz's decision.
		routes = append(routes, &routev3.Route{
			Match: &routev3.RouteMatch{
				PathSpecifier: &routev3.RouteMatch_ConnectMatcher_{ConnectMatcher: &routev3.RouteMatch_ConnectMatcher{}},
				Headers: []*routev3.HeaderMatcher{{
					Name: InspectHeader,
					HeaderMatchSpecifier: &routev3.HeaderMatcher_StringMatch{StringMatch: &matcherv3.StringMatcher{
						MatchPattern: &matcherv3.StringMatcher_Exact{Exact: "1"},
					}},
				}},
			},
			Action: &routev3.Route_Route{Route: &routev3.RouteAction{
				ClusterSpecifier: &routev3.RouteAction_Cluster{Cluster: InspectInternalCluster},
				UpgradeConfigs: []*routev3.RouteAction_UpgradeConfig{{
					UpgradeType:   "CONNECT",
					ConnectConfig: &routev3.RouteAction_UpgradeConfig_ConnectConfig{},
				}},
				Timeout: durationpb.New(0),
			}},
		})
	}
	return &routev3.RouteConfiguration{
		Name: RouteName,
		VirtualHosts: []*routev3.VirtualHost{{
			Name:    "all",
			Domains: []string{"*"},
			Routes: append(routes,
				&routev3.Route{
					Match: &routev3.RouteMatch{PathSpecifier: &routev3.RouteMatch_ConnectMatcher_{ConnectMatcher: &routev3.RouteMatch_ConnectMatcher{}}},
					Action: &routev3.Route_Route{Route: &routev3.RouteAction{
						ClusterSpecifier: &routev3.RouteAction_Cluster{Cluster: PinnedCluster},
						UpgradeConfigs: []*routev3.RouteAction_UpgradeConfig{{
							UpgradeType:   "CONNECT",
							ConnectConfig: &routev3.RouteAction_UpgradeConfig_ConnectConfig{},
						}},
						Timeout: durationpb.New(0), // tunnels live as long as the client keeps them
					}},
				},
				&routev3.Route{
					Match: &routev3.RouteMatch{PathSpecifier: &routev3.RouteMatch_Prefix{Prefix: "/"}},
					Action: &routev3.Route_Route{Route: &routev3.RouteAction{
						ClusterSpecifier: &routev3.RouteAction_Cluster{Cluster: PinnedCluster},
						Timeout:          durationpb.New(300 * time.Second),
					}},
				},
			),
		}},
	}
}

func extAuthz(clearRouteCache bool) *extauthzv3.ExtAuthz {
	return &extauthzv3.ExtAuthz{
		TransportApiVersion: corev3.ApiVersion_V3,
		// Fail closed: authz unreachable or erroring => 403.
		FailureModeAllow: false,
		ClearRouteCache:  clearRouteCache,
		StatusOnError:    &typev3.HttpStatus{Code: typev3.StatusCode_Forbidden},
		Services: &extauthzv3.ExtAuthz_GrpcService{GrpcService: &corev3.GrpcService{
			TargetSpecifier: &corev3.GrpcService_EnvoyGrpc_{EnvoyGrpc: &corev3.GrpcService_EnvoyGrpc{ClusterName: AuthzCluster}},
			Timeout:         durationpb.New(2 * time.Second),
		}},
	}
}

func stdoutAccessLog() []*accesslogv3.AccessLog {
	return []*accesslogv3.AccessLog{{
		Name:       "envoy.access_loggers.stdout",
		ConfigType: &accesslogv3.AccessLog_TypedConfig{TypedConfig: mustAny(&streamv3.StdoutAccessLog{})},
	}}
}

func routerFilter() *hcmv3.HttpFilter {
	return &hcmv3.HttpFilter{
		Name:       "envoy.filters.http.router",
		ConfigType: &hcmv3.HttpFilter_TypedConfig{TypedConfig: mustAny(&routerv3.Router{})},
	}
}

func pinnedCluster() *clusterv3.Cluster {
	opts := &upstreamhttpv3.HttpProtocolOptions{
		UpstreamProtocolOptions: &upstreamhttpv3.HttpProtocolOptions_UseDownstreamProtocolConfig{
			UseDownstreamProtocolConfig: &upstreamhttpv3.HttpProtocolOptions_UseDownstreamHttpConfig{},
		},
		HttpFilters: stripPinFilters(),
	}
	return &clusterv3.Cluster{
		Name:                 PinnedCluster,
		ClusterDiscoveryType: &clusterv3.Cluster_Type{Type: clusterv3.Cluster_ORIGINAL_DST},
		LbPolicy:             clusterv3.Cluster_CLUSTER_PROVIDED,
		ConnectTimeout:       durationpb.New(10 * time.Second),
		LbConfig:             pinnedLB(),
		TypedExtensionProtocolOptions: map[string]*anypb.Any{
			"envoy.extensions.upstreams.http.v3.HttpProtocolOptions": mustAny(opts),
		},
	}
}

func pinnedLB() *clusterv3.Cluster_OriginalDstLbConfig_ {
	return &clusterv3.Cluster_OriginalDstLbConfig_{OriginalDstLbConfig: &clusterv3.Cluster_OriginalDstLbConfig{
		UseHttpHeader:  true,
		HttpHeaderName: UpstreamHeader,
	}}
}

func stripPinFilters() []*hcmv3.HttpFilter {
	return []*hcmv3.HttpFilter{
		// Strip the pin header after the load balancer used it, so the
		// vetted IP never reaches the destination. (A route-level
		// request_headers_to_remove runs before host selection.)
		{
			Name: "envoy.filters.http.header_mutation",
			ConfigType: &hcmv3.HttpFilter_TypedConfig{TypedConfig: mustAny(&headermutationv3.HeaderMutation{
				Mutations: &headermutationv3.Mutations{RequestMutations: []*mutationv3.HeaderMutation{{
					Action: &mutationv3.HeaderMutation_Remove{Remove: UpstreamHeader},
				}}},
			})},
		},
		{
			Name:       "envoy.filters.http.upstream_codec",
			ConfigType: &hcmv3.HttpFilter_TypedConfig{TypedConfig: mustAny(&upstreamcodecv3.UpstreamCodec{})},
		},
	}
}

func adsSource() *corev3.ConfigSource {
	return &corev3.ConfigSource{
		ResourceApiVersion:    corev3.ApiVersion_V3,
		ConfigSourceSpecifier: &corev3.ConfigSource_Ads{Ads: &corev3.AggregatedConfigSource{}},
	}
}

func mustAny(m proto.Message) *anypb.Any {
	a, err := anypb.New(m)
	if err != nil {
		panic(err) // only fails for nil/unregistered messages: a build bug
	}
	return a
}
