package mcp

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"gopkg.in/yaml.v3"

	"github.com/vibed-project/vibeD/internal/config"
	"github.com/vibed-project/vibeD/internal/store"
)

// The OpenShell presets in examples/openshell/policies allow and deny vibeD
// MCP tools by name. This test keeps them in step with the tools vibeD
// actually registers, so a renamed or new tool can't silently fall out of
// (or into) a preset.

const openshellPresetDir = "../../examples/openshell/policies"

// userToolsOnly satisfies store.UserStore so RegisterTools also registers the
// user/department tools. Only the tool list is read; the methods are never
// called.
type userToolsOnly struct{ store.UserStore }

type osPolicy struct {
	Version         int `yaml:"version"`
	NetworkPolicies map[string]struct {
		Endpoints []struct {
			Host        string `yaml:"host"`
			Path        string `yaml:"path"`
			Protocol    string `yaml:"protocol"`
			Enforcement string `yaml:"enforcement"`
			MCP         *struct {
				Versions     []string `yaml:"versions"`
				MaxBodyBytes uint32   `yaml:"max_body_bytes"`
			} `yaml:"mcp"`
			Rules []struct {
				Allow osMatch `yaml:"allow"`
			} `yaml:"rules"`
			DenyRules []osMatch `yaml:"deny_rules"`
		} `yaml:"endpoints"`
	} `yaml:"network_policies"`
}

type osMatch struct {
	Method string `yaml:"method"`
	Tool   *struct {
		Any []string `yaml:"any"`
	} `yaml:"tool"`
}

func registeredToolNames(t *testing.T) map[string]bool {
	t.Helper()
	server := mcp.NewServer(&mcp.Implementation{Name: "vibed-test", Version: "0.0.0"}, nil)
	RegisterTools(server, nil, config.LimitsConfig{}, userToolsOnly{}, nil)

	st, ct := mcp.NewInMemoryTransports()
	ss, err := server.Connect(context.Background(), st, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "0"}, nil).Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	names := map[string]bool{}
	for _, tool := range res.Tools {
		names[tool.Name] = true
	}
	return names
}

func TestOpenShellPresetsMatchRegisteredTools(t *testing.T) {
	tools := registeredToolNames(t)
	userTools := []string{"list_users", "get_user", "list_departments", "create_department"}

	files, err := filepath.Glob(filepath.Join(openshellPresetDir, "*.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no presets found in %s: %v", openshellPresetDir, err)
	}

	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			raw, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			var p osPolicy
			if err := yaml.Unmarshal(raw, &p); err != nil {
				t.Fatalf("parse: %v", err)
			}
			if p.Version != 1 {
				t.Errorf("version = %d, want 1", p.Version)
			}
			rule, ok := p.NetworkPolicies["vibed_mcp"]
			if !ok || len(rule.Endpoints) != 1 {
				t.Fatalf("want exactly one endpoint under network_policies.vibed_mcp")
			}
			ep := rule.Endpoints[0]
			if ep.Protocol != "mcp" || ep.Path != "/mcp" {
				t.Errorf("protocol/path = %q/%q, want mcp//mcp", ep.Protocol, ep.Path)
			}
			// OpenShell's default is audit, which allows everything.
			if ep.Enforcement != "enforce" {
				t.Errorf("enforcement = %q, want enforce", ep.Enforcement)
			}

			allowed := map[string]bool{}
			for _, r := range ep.Rules {
				if r.Allow.Method == "tools/call" && r.Allow.Tool != nil {
					for _, n := range r.Allow.Tool.Any {
						allowed[n] = true
					}
				}
			}
			denied := map[string]bool{}
			for _, d := range ep.DenyRules {
				if d.Method == "tools/call" && d.Tool != nil {
					for _, n := range d.Tool.Any {
						denied[n] = true
					}
				}
			}

			for n := range allowed {
				if !tools[n] {
					t.Errorf("allows unknown tool %q", n)
				}
				if denied[n] {
					t.Errorf("tool %q is both allowed and denied", n)
				}
			}
			for n := range denied {
				if !tools[n] {
					t.Errorf("denies unknown tool %q", n)
				}
			}
			// Every registered tool must be an explicit decision.
			var undecided []string
			for n := range tools {
				if !allowed[n] && !denied[n] {
					undecided = append(undecided, n)
				}
			}
			sort.Strings(undecided)
			if len(undecided) > 0 {
				t.Errorf("tools neither allowed nor denied: %v", undecided)
			}
			for _, n := range userTools {
				if allowed[n] {
					t.Errorf("user/department tool %q must not be allowed by a preset", n)
				}
			}

			// Presets that deploy send files inline; the OpenShell default
			// body limit (64 KiB) would reject them.
			if allowed["deploy_artifact"] || allowed["update_artifact"] {
				limit := config.Default().Limits.MaxTotalFileSize
				if ep.MCP == nil || int64(ep.MCP.MaxBodyBytes) < int64(limit) {
					t.Errorf("mcp.max_body_bytes must be >= limits.maxTotalFileSize (%d) for presets that deploy", limit)
				}
			}
		})
	}
}
