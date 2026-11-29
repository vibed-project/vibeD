package egressxds

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/envoyproxy/go-control-plane/pkg/cache/types"
	cachev3 "github.com/envoyproxy/go-control-plane/pkg/cache/v3"
	resourcev3 "github.com/envoyproxy/go-control-plane/pkg/resource/v3"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/vibed-project/vibeD/internal/egressca"
)

var update = flag.Bool("update", false, "rewrite golden files")

// render turns resources into stable, indented JSON (protojson randomizes
// whitespace on purpose, so normalize through encoding/json).
func render(t *testing.T, r Resources) []byte {
	t.Helper()
	out := map[string][]json.RawMessage{}
	for name, group := range map[string][]types.Resource{"listeners": r.Listeners, "routes": r.Routes, "clusters": r.Clusters, "secrets": r.Secrets} {
		for _, res := range group {
			b, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(res)
			if err != nil {
				t.Fatal(err)
			}
			out[name] = append(out[name], b)
		}
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, raw, "", "  "); err != nil {
		t.Fatal(err)
	}
	buf.WriteByte('\n')
	return buf.Bytes()
}

// TestGoldenDefault pins the generated config with no inspected hosts. It is
// the xDS form of the static config the chart shipped in #146; review any
// diff here as a change to the egress security boundary.
func TestGoldenDefault(t *testing.T) {
	got := render(t, Build(Config{ListenPort: 3128}))
	path := filepath.Join("testdata", "default.golden.json")
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test -update)", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("generated xDS differs from %s; run `go test ./internal/egressxds -update` and review the diff", path)
	}
}

// TestSecurityInvariants spells out the settings the golden file must keep,
// so a careless -update can't silently drop one.
func TestSecurityInvariants(t *testing.T) {
	var doc struct {
		Listeners []map[string]any `json:"listeners"`
		Clusters  []map[string]any `json:"clusters"`
	}
	if err := json.Unmarshal(render(t, Build(Config{ListenPort: 3128})), &doc); err != nil {
		t.Fatal(err)
	}
	s := string(render(t, Build(Config{ListenPort: 3128})))
	for _, want := range []string{
		`"use_remote_address": true`,
		`"skip_xff_append": true`,
		`"status_on_error": {`,
		`"cluster_name": "authz"`,
		`"http_header_name": "x-vibed-egress-upstream"`,
		`"remove": "x-vibed-egress-upstream"`,
		`"type": "ORIGINAL_DST"`,
	} {
		if !bytes.Contains([]byte(s), []byte(want)) {
			t.Errorf("generated config lost %s", want)
		}
	}
	// failure_mode_allow must be false. proto3 omits false, so it must not
	// appear at all.
	if bytes.Contains([]byte(s), []byte(`"failure_mode_allow"`)) {
		t.Error("ext_authz failure_mode_allow must stay false (fail closed)")
	}
	if len(doc.Listeners) != 1 || len(doc.Clusters) != 1 {
		t.Fatalf("want 1 listener and 1 cluster, got %d/%d", len(doc.Listeners), len(doc.Clusters))
	}
}

func TestSnapshotConsistentAndVersionStable(t *testing.T) {
	r := Build(Config{ListenPort: 3128})
	v1, err := Version(r)
	if err != nil {
		t.Fatal(err)
	}
	v2, _ := Version(Build(Config{ListenPort: 3128}))
	if v1 != v2 {
		t.Fatalf("version not deterministic: %s vs %s", v1, v2)
	}
	if v3, _ := Version(Build(Config{ListenPort: 3129})); v3 == v1 {
		t.Fatal("version must change when the config changes")
	}

	s := NewServer(nil)
	if err := s.Set(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	snap, err := s.cache.GetSnapshot(NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if got := snap.GetVersion(resourcev3.ListenerType); got != v1 {
		t.Fatalf("snapshot version = %s, want %s", got, v1)
	}
	if n := len(snap.GetResources(resourcev3.RouteType)); n != 1 {
		t.Fatalf("snapshot routes = %d", n)
	}
	var _ cachev3.ResourceSnapshot = snap
}

func inspectCfg() Config {
	return Config{ListenPort: 3128, Inspect: []InspectHost{
		{Host: "b.example.com", CertPEM: []byte("CERT-B"), KeyPEM: []byte("KEY-B")},
		{Host: "a.example.com", CertPEM: []byte("CERT-A"), KeyPEM: []byte("KEY-A")},
	}}
}

// TestGoldenInspect pins the TLS-inspection config for two hosts.
func TestGoldenInspect(t *testing.T) {
	got := render(t, Build(inspectCfg()))
	path := filepath.Join("testdata", "inspect.golden.json")
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test -update)", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("generated xDS differs from %s; run `go test ./internal/egressxds -update` and review the diff", path)
	}
}

func TestInspectInvariants(t *testing.T) {
	r := Build(inspectCfg())
	if len(r.Listeners) != 2 || len(r.Secrets) != 2 || len(r.Clusters) != 4 {
		t.Fatalf("want 2 listeners, 4 clusters, 2 secrets; got %d/%d/%d", len(r.Listeners), len(r.Clusters), len(r.Secrets))
	}
	s := string(render(t, r))
	for _, want := range []string{
		// inspection only on ext_authz's say-so
		`"name": "x-vibed-inspect"`,
		`"clear_route_cache": true`,
		// sandbox IP carried into the internal hop
		`"envoy.transport_sockets.upstream_proxy_protocol"`,
		`"envoy.filters.listener.proxy_protocol"`,
		// inner hop is re-authorized, and fronting is refused
		`"hop": "inspect"`,
		`"status": 421`,
		// real destination verified for exactly the host
		`"sni": "a.example.com"`,
		`"exact": "a.example.com"`,
		`"filename": "/etc/ssl/certs/ca-certificates.crt"`,
		`"name": "leaf:a.example.com"`,
		`"server_names": [`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("inspect config lost %s", want)
		}
	}
	if strings.Contains(s, `"failure_mode_allow"`) {
		t.Error("ext_authz must stay fail-closed on both hops")
	}
	// Deterministic regardless of input order.
	c := inspectCfg()
	c.Inspect[0], c.Inspect[1] = c.Inspect[1], c.Inspect[0]
	if v1, _ := Version(r); func() string { v, _ := Version(Build(c)); return v }() != v1 {
		t.Error("version must not depend on host order")
	}
	// The inspect listener has no catch-all chain.
	if strings.Count(s, `"filter_chain_match"`) != 2 {
		t.Error("each inspect chain must match an SNI; no default chain")
	}
}

func TestPublisher(t *testing.T) {
	ctx := context.Background()
	certPEM, keyPEM, err := egressca.Generate(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ca, _ := egressca.Parse(certPEM, keyPEM)
	hosts := []string{"a.example.com", "bad/host"}
	srv := NewServer(nil)
	p := &Publisher{
		Server: srv, Base: Config{ListenPort: 3128},
		Issuer: &egressca.Issuer{CA: ca},
		Hosts:  func(context.Context) ([]string, error) { return hosts, nil },
	}
	if err := p.Publish(ctx); err != nil {
		t.Fatal(err)
	}
	snap, _ := srv.cache.GetSnapshot(NodeID)
	if n := len(snap.GetResources(resourcev3.SecretType)); n != 1 {
		t.Fatalf("one mintable host => one secret, got %d", n)
	}
	v1 := snap.GetVersion(resourcev3.ListenerType)

	hosts = nil
	_ = p.Publish(ctx)
	snap, _ = srv.cache.GetSnapshot(NodeID)
	if len(snap.GetResources(resourcev3.SecretType)) != 0 || len(snap.GetResources(resourcev3.ListenerType)) != 1 || snap.GetVersion(resourcev3.ListenerType) == v1 {
		t.Fatal("removing the last inspected host must drop the inspect listener and secrets")
	}

	// No issuer: inspection off, Hosts never consulted.
	p2 := &Publisher{Server: NewServer(nil), Base: Config{ListenPort: 3128},
		Hosts: func(context.Context) ([]string, error) { t.Fatal("Hosts called without issuer"); return nil, nil }}
	if err := p2.Publish(ctx); err != nil {
		t.Fatal(err)
	}
}
