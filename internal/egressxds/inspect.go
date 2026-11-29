package egressxds

import (
	"time"

	clusterv3 "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	endpointv3 "github.com/envoyproxy/go-control-plane/envoy/config/endpoint/v3"
	listenerv3 "github.com/envoyproxy/go-control-plane/envoy/config/listener/v3"
	routev3 "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	extauthzv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/ext_authz/v3"
	proxyprotocolv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/listener/proxy_protocol/v3"
	tlsinspectorv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/listener/tls_inspector/v3"
	hcmv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/http_connection_manager/v3"
	internalupstreamv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/transport_sockets/internal_upstream/v3"
	tlsproxyprotocolv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/transport_sockets/proxy_protocol/v3"
	rawbufferv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/transport_sockets/raw_buffer/v3"
	tlsv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/transport_sockets/tls/v3"
	upstreamhttpv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/upstreams/http/v3"
	matcherv3 "github.com/envoyproxy/go-control-plane/envoy/type/matcher/v3"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// The TLS-inspection path, for a CONNECT ext_authz marked with InspectHeader:
//
//	sandbox ─CONNECT h:443─▶ egress listener ─(CONNECT terminated, raw bytes,
//	  PROXY protocol header with the sandbox IP)─▶ internal "inspect" listener
//	  ─(TLS terminated with the leaf for SNI h)─▶ HCM: ext_authz again
//	  (hop=inspect, source = sandbox IP from PROXY protocol), Host must equal
//	  h ─▶ cluster "inspect_tls:h": TLS re-originated to the IP ext_authz
//	  pinned, SNI h, certificate verified against the system bundle for h.
//
// The internal listener isn't reachable from the network, and its PROXY
// header is written by the gateway before any client byte, so the source IP
// can't be forged.

func leafSecretName(host string) string     { return "leaf:" + host }
func inspectClusterName(host string) string { return "inspect_tls:" + host }

func inspectListener(hosts []InspectHost) *listenerv3.Listener {
	chains := make([]*listenerv3.FilterChain, 0, len(hosts))
	for _, h := range hosts {
		chains = append(chains, inspectChain(h.Host))
	}
	return &listenerv3.Listener{
		Name:              InspectListener,
		ListenerSpecifier: &listenerv3.Listener_InternalListener{InternalListener: &listenerv3.Listener_InternalListenerConfig{}},
		ListenerFilters: []*listenerv3.ListenerFilter{
			{
				Name:       "envoy.filters.listener.proxy_protocol",
				ConfigType: &listenerv3.ListenerFilter_TypedConfig{TypedConfig: mustAny(&proxyprotocolv3.ProxyProtocol{})},
			},
			{
				Name:       "envoy.filters.listener.tls_inspector",
				ConfigType: &listenerv3.ListenerFilter_TypedConfig{TypedConfig: mustAny(&tlsinspectorv3.TlsInspector{})},
			},
		},
		// No default chain: a ClientHello for any other SNI is dropped.
		FilterChains: chains,
	}
}

func inspectChain(host string) *listenerv3.FilterChain {
	downstreamTLS := &tlsv3.DownstreamTlsContext{
		CommonTlsContext: &tlsv3.CommonTlsContext{
			AlpnProtocols: []string{"h2", "http/1.1"},
			TlsCertificateSdsSecretConfigs: []*tlsv3.SdsSecretConfig{{
				Name:      leafSecretName(host),
				SdsConfig: adsSource(),
			}},
		},
	}
	hcm := &hcmv3.HttpConnectionManager{
		StatPrefix:       "inspect",
		CodecType:        hcmv3.HttpConnectionManager_AUTO,
		UseRemoteAddress: wrapperspb.Bool(true),
		SkipXffAppend:    true,
		AccessLog:        stdoutAccessLog(),
		RouteSpecifier: &hcmv3.HttpConnectionManager_RouteConfig{RouteConfig: &routev3.RouteConfiguration{
			Name: "inspect:" + host,
			VirtualHosts: []*routev3.VirtualHost{
				{
					Name:    host,
					Domains: []string{host, host + ":443"},
					Routes: []*routev3.Route{{
						Match: &routev3.RouteMatch{PathSpecifier: &routev3.RouteMatch_Prefix{Prefix: "/"}},
						Action: &routev3.Route_Route{Route: &routev3.RouteAction{
							ClusterSpecifier: &routev3.RouteAction_Cluster{Cluster: inspectClusterName(host)},
							Timeout:          durationpb.New(300 * time.Second),
						}},
						// Tell ext_authz this is the decrypted inner request.
						TypedPerFilterConfig: map[string]*anypb.Any{
							"envoy.filters.http.ext_authz": mustAny(&extauthzv3.ExtAuthzPerRoute{
								Override: &extauthzv3.ExtAuthzPerRoute_CheckSettings{CheckSettings: &extauthzv3.CheckSettings{
									ContextExtensions: map[string]string{HopContextKey: HopInspect},
								}},
							}),
						},
					}},
				},
				{
					// Host doesn't match the TLS server name (domain fronting).
					Name:    "mismatch",
					Domains: []string{"*"},
					Routes: []*routev3.Route{{
						Match: &routev3.RouteMatch{PathSpecifier: &routev3.RouteMatch_Prefix{Prefix: "/"}},
						Action: &routev3.Route_DirectResponse{DirectResponse: &routev3.DirectResponseAction{
							Status: 421,
							Body: &corev3.DataSource{Specifier: &corev3.DataSource_InlineString{
								InlineString: `{"error":"egress_denied","reason":"host_sni_mismatch"}`,
							}},
						}},
					}},
				},
			},
		}},
		HttpFilters: []*hcmv3.HttpFilter{
			{
				Name:       "envoy.filters.http.ext_authz",
				ConfigType: &hcmv3.HttpFilter_TypedConfig{TypedConfig: mustAny(extAuthz(false))},
			},
			routerFilter(),
		},
	}
	return &listenerv3.FilterChain{
		Name:             "inspect:" + host,
		FilterChainMatch: &listenerv3.FilterChainMatch{ServerNames: []string{host}},
		TransportSocket: &corev3.TransportSocket{
			Name:       "envoy.transport_sockets.tls",
			ConfigType: &corev3.TransportSocket_TypedConfig{TypedConfig: mustAny(downstreamTLS)},
		},
		Filters: []*listenerv3.Filter{{
			Name:       "envoy.filters.network.http_connection_manager",
			ConfigType: &listenerv3.Filter_TypedConfig{TypedConfig: mustAny(hcm)},
		}},
	}
}

func inspectInternalCluster() *clusterv3.Cluster {
	// raw bytes → internal listener, prefixed with a PROXY v2 header carrying
	// the sandbox's address (the outer downstream connection's).
	internal := &internalupstreamv3.InternalUpstreamTransport{
		TransportSocket: &corev3.TransportSocket{
			Name:       "envoy.transport_sockets.raw_buffer",
			ConfigType: &corev3.TransportSocket_TypedConfig{TypedConfig: mustAny(&rawbufferv3.RawBuffer{})},
		},
	}
	pp := &tlsproxyprotocolv3.ProxyProtocolUpstreamTransport{
		Config: &corev3.ProxyProtocolConfig{Version: corev3.ProxyProtocolConfig_V2},
		TransportSocket: &corev3.TransportSocket{
			Name:       "envoy.transport_sockets.internal_upstream",
			ConfigType: &corev3.TransportSocket_TypedConfig{TypedConfig: mustAny(internal)},
		},
	}
	return &clusterv3.Cluster{
		Name:                 InspectInternalCluster,
		ClusterDiscoveryType: &clusterv3.Cluster_Type{Type: clusterv3.Cluster_STATIC},
		ConnectTimeout:       durationpb.New(2 * time.Second),
		LoadAssignment: &endpointv3.ClusterLoadAssignment{
			ClusterName: InspectInternalCluster,
			Endpoints: []*endpointv3.LocalityLbEndpoints{{LbEndpoints: []*endpointv3.LbEndpoint{{
				HostIdentifier: &endpointv3.LbEndpoint_Endpoint{Endpoint: &endpointv3.Endpoint{
					Address: &corev3.Address{Address: &corev3.Address_EnvoyInternalAddress{EnvoyInternalAddress: &corev3.EnvoyInternalAddress{
						AddressNameSpecifier: &corev3.EnvoyInternalAddress_ServerListenerName{ServerListenerName: InspectListener},
					}}},
				}},
			}}}},
		},
		TransportSocket: &corev3.TransportSocket{
			Name:       "envoy.transport_sockets.upstream_proxy_protocol",
			ConfigType: &corev3.TransportSocket_TypedConfig{TypedConfig: mustAny(pp)},
		},
	}
}

func inspectUpstreamCluster(host, caFile string) *clusterv3.Cluster {
	upstreamTLS := &tlsv3.UpstreamTlsContext{
		Sni: host,
		CommonTlsContext: &tlsv3.CommonTlsContext{
			AlpnProtocols: []string{"h2", "http/1.1"},
			ValidationContextType: &tlsv3.CommonTlsContext_ValidationContext{ValidationContext: &tlsv3.CertificateValidationContext{
				TrustedCa: &corev3.DataSource{Specifier: &corev3.DataSource_Filename{Filename: caFile}},
				MatchTypedSubjectAltNames: []*tlsv3.SubjectAltNameMatcher{{
					SanType: tlsv3.SubjectAltNameMatcher_DNS,
					Matcher: &matcherv3.StringMatcher{MatchPattern: &matcherv3.StringMatcher_Exact{Exact: host}},
				}},
			}},
		},
	}
	opts := &upstreamhttpv3.HttpProtocolOptions{
		// h2 or HTTP/1.1, whatever the destination negotiates via ALPN.
		UpstreamProtocolOptions: &upstreamhttpv3.HttpProtocolOptions_AutoConfig{AutoConfig: &upstreamhttpv3.HttpProtocolOptions_AutoHttpConfig{}},
		HttpFilters:             stripPinFilters(),
	}
	return &clusterv3.Cluster{
		Name:                 inspectClusterName(host),
		ClusterDiscoveryType: &clusterv3.Cluster_Type{Type: clusterv3.Cluster_ORIGINAL_DST},
		LbPolicy:             clusterv3.Cluster_CLUSTER_PROVIDED,
		ConnectTimeout:       durationpb.New(10 * time.Second),
		LbConfig:             pinnedLB(),
		TransportSocket: &corev3.TransportSocket{
			Name:       "envoy.transport_sockets.tls",
			ConfigType: &corev3.TransportSocket_TypedConfig{TypedConfig: mustAny(upstreamTLS)},
		},
		TypedExtensionProtocolOptions: map[string]*anypb.Any{
			"envoy.extensions.upstreams.http.v3.HttpProtocolOptions": mustAny(opts),
		},
	}
}

func leafSecret(h InspectHost) *tlsv3.Secret {
	return &tlsv3.Secret{
		Name: leafSecretName(h.Host),
		Type: &tlsv3.Secret_TlsCertificate{TlsCertificate: &tlsv3.TlsCertificate{
			CertificateChain: &corev3.DataSource{Specifier: &corev3.DataSource_InlineBytes{InlineBytes: h.CertPEM}},
			PrivateKey:       &corev3.DataSource{Specifier: &corev3.DataSource_InlineBytes{InlineBytes: h.KeyPEM}},
		}},
	}
}
