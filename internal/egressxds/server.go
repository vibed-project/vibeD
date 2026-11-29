package egressxds

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"

	clusterservice "github.com/envoyproxy/go-control-plane/envoy/service/cluster/v3"
	discoverygrpc "github.com/envoyproxy/go-control-plane/envoy/service/discovery/v3"
	listenerservice "github.com/envoyproxy/go-control-plane/envoy/service/listener/v3"
	routeservice "github.com/envoyproxy/go-control-plane/envoy/service/route/v3"
	secretservice "github.com/envoyproxy/go-control-plane/envoy/service/secret/v3"
	"github.com/envoyproxy/go-control-plane/pkg/cache/types"
	cachev3 "github.com/envoyproxy/go-control-plane/pkg/cache/v3"
	resourcev3 "github.com/envoyproxy/go-control-plane/pkg/resource/v3"
	serverv3 "github.com/envoyproxy/go-control-plane/pkg/server/v3"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
)

// NodeID is the Envoy node id the chart's bootstrap sets. Every gateway
// replica uses it, so they all receive the same snapshot.
const NodeID = "vibed-egress"

// Server publishes Resources to Envoy over ADS.
type Server struct {
	cache  cachev3.SnapshotCache
	logger *slog.Logger
}

// NewServer creates the snapshot cache. Call Set before Envoy connects (an
// Envoy that connects first just waits for the first snapshot).
func NewServer(logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	return &Server{cache: cachev3.NewSnapshotCache(true, cachev3.IDHash{}, nil), logger: logger}
}

// Set publishes r. The version is a content hash, so re-setting identical
// resources is a no-op for Envoy.
func (s *Server) Set(ctx context.Context, r Resources) error {
	version, err := Version(r)
	if err != nil {
		return err
	}
	snap, err := cachev3.NewSnapshot(version, map[resourcev3.Type][]types.Resource{
		resourcev3.ListenerType: r.Listeners,
		resourcev3.RouteType:    r.Routes,
		resourcev3.ClusterType:  r.Clusters,
		resourcev3.SecretType:   r.Secrets,
	})
	if err != nil {
		return err
	}
	if err := snap.Consistent(); err != nil {
		return fmt.Errorf("egress xds snapshot inconsistent: %w", err)
	}
	if err := s.cache.SetSnapshot(ctx, NodeID, snap); err != nil {
		return err
	}
	s.logger.Info("egress xds snapshot published", "version", version, "inspectedHosts", len(r.Secrets))
	return nil
}

// Register adds the ADS and per-type discovery services to gs.
func (s *Server) Register(ctx context.Context, gs *grpc.Server) {
	srv := serverv3.NewServer(ctx, s.cache, nil)
	discoverygrpc.RegisterAggregatedDiscoveryServiceServer(gs, srv)
	listenerservice.RegisterListenerDiscoveryServiceServer(gs, srv)
	routeservice.RegisterRouteDiscoveryServiceServer(gs, srv)
	clusterservice.RegisterClusterDiscoveryServiceServer(gs, srv)
	secretservice.RegisterSecretDiscoveryServiceServer(gs, srv)
}

// Version hashes the deterministic wire form of every resource.
func Version(r Resources) (string, error) {
	h := sha256.New()
	for _, group := range [][]types.Resource{r.Listeners, r.Routes, r.Clusters, r.Secrets} {
		for _, res := range group {
			b, err := proto.MarshalOptions{Deterministic: true}.Marshal(res)
			if err != nil {
				return "", err
			}
			h.Write(b)
		}
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:16], nil
}
