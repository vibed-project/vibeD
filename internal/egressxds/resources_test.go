package egressxds

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/envoyproxy/go-control-plane/pkg/cache/types"
	cachev3 "github.com/envoyproxy/go-control-plane/pkg/cache/v3"
	resourcev3 "github.com/envoyproxy/go-control-plane/pkg/resource/v3"
	"google.golang.org/protobuf/encoding/protojson"
)

var update = flag.Bool("update", false, "rewrite golden files")

// render turns resources into stable, indented JSON (protojson randomizes
// whitespace on purpose, so normalize through encoding/json).
func render(t *testing.T, r Resources) []byte {
	t.Helper()
	out := map[string][]json.RawMessage{}
	for name, group := range map[string][]types.Resource{"listeners": r.Listeners, "routes": r.Routes, "clusters": r.Clusters} {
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
