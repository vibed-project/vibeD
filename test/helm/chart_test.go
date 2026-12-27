// Package helm runs `helm template` against the vibeD chart with various
// value overrides and asserts that the hardening knobs the v0.4.0 review
// landed are still present in the rendered manifests. These tests don't
// touch Go code — they catch chart refactors that accidentally strip
// securityContext fields, DNS lockdown rules, the Squid TTL config, or any
// of the new gate/audit/log flags.
//
// Skips cleanly when `helm` isn't on PATH (e.g. minimal CI images) so a
// missing binary doesn't fail the whole test suite.
package helm

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/vibed-project/vibeD/internal/config"
)

// chartPath returns the absolute path to the vibeD chart, derived from this
// test file's location so it works regardless of where `go test` is invoked.
func chartPath(t *testing.T) string {
	t.Helper()
	_, here, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("can't resolve caller for chart path")
	}
	// test/helm/chart_test.go → ../../deploy/helm/vibed
	return filepath.Join(filepath.Dir(here), "..", "..", "deploy", "helm", "vibed")
}

// helmRender runs `helm template` with the given --set overrides and returns
// stdout, stderr and the command error. Skips the test (not fails) when
// `helm` isn't installed.
func helmRender(t *testing.T, sets ...string) (string, string, error) {
	t.Helper()
	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skipf("helm not on PATH; skipping chart render test")
	}
	args := []string{"template", chartPath(t)}
	for _, s := range sets {
		args = append(args, "--set", s)
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.Command(helm, args...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	return stdout.String(), stderr.String(), err
}

// helmTemplate renders the chart with the given --set overrides and returns
// the stdout, failing the test if the render fails.
func helmTemplate(t *testing.T, sets ...string) string {
	t.Helper()
	out, stderr, err := helmRender(t, sets...)
	if err != nil {
		t.Fatalf("helm template failed: %v\nstderr:\n%s", err, stderr)
	}
	return out
}

// containsAll asserts every want string is in render; reports the first miss
// with enough context for someone to fix the chart.
func containsAll(t *testing.T, label, render string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(render, w) {
			t.Errorf("[%s] rendered chart is missing %q\n(first 200 chars of render: %.200s)", label, w, render)
		}
	}
}

// TestEgressProxyHardening pins the Pod + container securityContext fields
// on the egress-proxy Deployment. A Helm refactor that drops any of these
// turns the egress chokepoint back into a root-with-writable-FS process.
func TestEgressProxyHardening(t *testing.T) {
	r := helmTemplate(t, "egressControl.enabled=true")
	containsAll(t, "egress-proxy securityContext", r,
		"runAsNonRoot: true",
		"runAsUser: 13",
		"fsGroup: 13",
		"readOnlyRootFilesystem: true",
		"capabilities: { drop: [\"ALL\"] }",
		"seccompProfile: { type: RuntimeDefault }",
	)
}

// TestSquidConfigHasRebindingMitigation pins the DNS TTL clamps that close
// the rebinding window between authz approval and the CONNECT lookup.
func TestSquidConfigHasRebindingMitigation(t *testing.T) {
	r := helmTemplate(t, "egressControl.enabled=true")
	containsAll(t, "Squid DNS TTL", r,
		"positive_dns_ttl 1 hour",
		"negative_dns_ttl 5 minutes",
	)
}

// TestSquidExternalAclFormatUsesDST pins the format tokens Squid passes to
// the authz helper. Both %>ru (log_format-only) and %URI (documented for
// external_acl but practically returns "-" without credentials on
// ubuntu/squid:edge) silently substituted the placeholder "-", which the
// helper then sent as host="-" → authz denies every request. %DST is the
// destination-hostname token that's reliably populated and is exactly what
// we want to authorize on. The test makes this regression a build failure.
func TestSquidExternalAclFormatUsesDST(t *testing.T) {
	r := helmTemplate(t, "egressControl.enabled=true")
	containsAll(t, "Squid external_acl format", r,
		"external_acl_type vibed_egress",
		"%SRC %DST",
	)
	// Scan only the active external_acl_type line; comments above it can
	// legitimately mention old tokens for context.
	for _, line := range strings.Split(r, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "external_acl_type") {
			continue
		}
		for _, bad := range []string{"%>ru", "%URI"} {
			if strings.Contains(trimmed, bad) {
				t.Errorf("external_acl_type still uses %q (returns '-' in practice). Use '%%DST'. Line: %s", bad, trimmed)
			}
		}
	}
}

// TestSquidServedSourcePortAllowed pins the Safe_ports widening that lets
// the runner-agent's served source pull (vibeD Service port, default 8080)
// through Squid's pre-authz gate. Without this, Squid 403s on Safe_ports
// before the authz helper runs and every served-backed deploy stays
// Phase=Starting.
func TestSquidServedSourcePortAllowed(t *testing.T) {
	r := helmTemplate(t, "egressControl.enabled=true")
	containsAll(t, "Safe_ports widened for served port", r,
		"acl Safe_ports port 80 443 8080",
	)
	// S3 backend keeps the narrow list (pre-signed URLs are always 80/443).
	r2 := helmTemplate(t,
		"egressControl.enabled=true",
		"config.storage.tarball.backend=s3",
	)
	if !strings.Contains(r2, "acl Safe_ports port 80 443\n") {
		t.Error("s3 backend should keep narrow Safe_ports (80+443) — pre-signed URLs are public ports")
	}
	if strings.Contains(r2, "Safe_ports port 80 443 8080") {
		t.Error("s3 backend should NOT widen Safe_ports — that's a served-only concern")
	}
}

// TestSandboxNetworkPolicyDNSLockdown pins the DNS egress selector that
// stops sandboxes from tunneling data via 8.8.8.8 or an attacker-controlled
// resolver. The cluster admin can override the selector, but the default
// must lock to CoreDNS in kube-system.
func TestSandboxNetworkPolicyDNSLockdown(t *testing.T) {
	r := helmTemplate(t, "networkPolicy.enabled=true")
	containsAll(t, "sandbox NP DNS selector", r,
		"kubernetes.io/metadata.name: kube-system",
		"k8s-app: kube-dns",
	)
	// The egress section must include the kube-dns selector together with
	// the :53 ports — i.e. there must be no rule allowing :53 without a `to:`
	// block. We check by searching for the legacy unrestricted form.
	bad := "- ports:\n        - { protocol: UDP, port: 53 }\n        - { protocol: TCP, port: 53 }"
	if strings.Contains(r, bad) {
		t.Errorf("sandbox NetworkPolicy still has unrestricted :53 egress (no `to:` selector). DNS tunneling is wide open. Found:\n%s", bad)
	}
}

// TestControllerStrictFlagWiring pins the --template-validation-strict CLI
// flag that flips the BYO gate from fail-open to fail-closed.
func TestControllerStrictFlagWiring(t *testing.T) {
	r := helmTemplate(t, "templateValidation.strict=true")
	containsAll(t, "controller strict flag", r,
		"--template-validation-strict=true",
	)
}

// TestAuditFailClosedWiring pins the audit failClosed field in the config
// ConfigMap so a refactor doesn't drop it silently.
func TestAuditFailClosedWiring(t *testing.T) {
	r := helmTemplate(t, "config.audit.failClosed=true")
	containsAll(t, "audit.failClosed", r,
		"failClosed: true",
	)
}

// TestLogStreamCapWiring pins the per-user log stream cap config key.
func TestLogStreamCapWiring(t *testing.T) {
	r := helmTemplate(t, "config.limits.maxConcurrentLogStreamsPerUser=7")
	containsAll(t, "log stream cap", r,
		"maxConcurrentLogStreamsPerUser: 7",
	)
}

// TestDefaultsAreSafe spot-checks that a fresh `helm template` (no overrides)
// keeps the defaults the security review committed to: BYO validation on,
// egress proxy off (governance opt-in), log cap at 10.
func TestDefaultsAreSafe(t *testing.T) {
	r := helmTemplate(t)
	containsAll(t, "default values", r,
		"--validate-images=true",
		"--template-validation-strict=false",
		"maxConcurrentLogStreamsPerUser: 10",
		"failClosed: false",
	)
}

// TestS3CredentialsWiring: with the s3 tarball backend the API server and the
// controller both need S3 access. credentialsSecret is loaded into both pods,
// and both ServiceAccounts take annotations (IRSA / workload identity).
func TestS3CredentialsWiring(t *testing.T) {
	r := helmTemplate(t,
		"config.storage.tarball.backend=s3",
		"config.storage.tarball.s3.bucket=b",
		"config.storage.tarball.s3.credentialsSecret=s3creds",
		"serviceAccount.annotations.irsa=server-role",
		"controller.serviceAccount.annotations.irsa=controller-role",
	)
	if n := strings.Count(r, "name: s3creds"); n != 2 {
		t.Errorf("credentialsSecret loaded into %d pods, want 2 (API server + controller)", n)
	}
	containsAll(t, "service account annotations", r, "irsa: server-role", "irsa: controller-role")

	if d := helmTemplate(t); strings.Contains(d, "secretRef:\n                name: s3creds") || strings.Contains(d, "irsa:") {
		t.Error("default render must not reference S3 credentials or annotations")
	}
}

// TestS3UsePathStyleRendering: usePathStyle is left out unless set, so the
// binary's default (path-style for a custom endpoint) applies; an explicit
// false must reach the config for virtual-hosted-only services.
func TestS3UsePathStyleRendering(t *testing.T) {
	if strings.Contains(helmTemplate(t), "usePathStyle") {
		t.Error("default render sets usePathStyle; it must be left to the binary's default")
	}
	containsAll(t, "explicit false", helmTemplate(t, "config.storage.tarball.s3.usePathStyle=false"), "usePathStyle: false")
}

// TestBooleanSwitchesHonourFalse pins that boolean values can be turned off
// as well as on. `x | default true` renders true for an explicit false
// (Sprig treats false as empty), which once made these switches impossible
// to disable.
func TestBooleanSwitchesHonourFalse(t *testing.T) {
	for _, c := range []struct{ set, want string }{
		{"config.gc.enabled=true", "gc:\n      enabled: true"},
		{"config.gc.enabled=false", "gc:\n      enabled: false"},
		{"templateValidation.enabled=true", "--validate-images=true"},
		{"templateValidation.enabled=false", "--validate-images=false"},
	} {
		containsAll(t, c.set, helmTemplate(t, c.set), c.want)
	}
}

// TestSquidHelperDebugOffByDefault pins that the egress helper's per-request
// debug log (source IP and destination host of every sandbox connection) is
// off unless egressControl.debug=true is set explicitly.
func TestSquidHelperDebugOffByDefault(t *testing.T) {
	const env = "VIBED_SQUID_HELPER_DEBUG"
	for _, c := range []struct {
		sets []string
		want bool
	}{
		{[]string{"egressControl.enabled=true"}, false},
		{[]string{"egressControl.enabled=true", "egressControl.debug=false"}, false},
		{[]string{"egressControl.enabled=true", "egressControl.debug=true"}, true},
	} {
		if got := strings.Contains(helmTemplate(t, c.sets...), env); got != c.want {
			t.Errorf("%v: %s rendered = %v, want %v", c.sets, env, got, c.want)
		}
	}
}

// TestCaddyReplicaCountGuard pins that the chart refuses more than one Caddy
// replica: the router programs routes through the load-balanced Service and
// each replica keeps its own in-memory config, so replicas would shard routes.
func TestCaddyReplicaCountGuard(t *testing.T) {
	_, stderr, err := helmRender(t, "caddy.replicaCount=2")
	if err == nil {
		t.Fatal("helm template with caddy.replicaCount=2 succeeded, want a render failure")
	}
	if !strings.Contains(stderr, "caddy.replicaCount must be 1") {
		t.Errorf("render failed without the replicaCount message:\n%s", stderr)
	}
	helmTemplate(t, "caddy.replicaCount=1")
	helmTemplate(t, "caddy.enabled=false", "caddy.replicaCount=2")
}

// TestGatewayAPIOffByDefault pins that a default install renders no Gateway
// API objects (the CRDs may not exist) and keeps the Ingress path unchanged.
func TestGatewayAPIOffByDefault(t *testing.T) {
	if r := helmTemplate(t); strings.Contains(r, "gateway.networking.k8s.io") {
		t.Error("default render contains Gateway API objects; gateway.enabled must default to false")
	}
	containsAll(t, "ingress still renders", helmTemplate(t, "ingress.enabled=true"),
		"kind: Ingress",
	)
}

// TestGatewayAPIRoutes pins the HTTPRoute for the vibeD Service (API, UI,
// MCP) when gateway.enabled is set with parentRefs, and that no Gateway is
// created unless asked for.
func TestGatewayAPIRoutes(t *testing.T) {
	sets := []string{
		"gateway.enabled=true",
		"gateway.parentRefs[0].name=eg",
		"gateway.parentRefs[0].namespace=envoy-gateway-system",
		"gateway.hostnames[0]=vibed.example.com",
	}
	r := helmTemplate(t, sets...)
	containsAll(t, "api route", r,
		"apiVersion: gateway.networking.k8s.io/v1\nkind: HTTPRoute\nmetadata:\n  name: release-name-vibed\n",
		"    - name: eg\n      namespace: envoy-gateway-system\n",
		`- "vibed.example.com"`,
		"path: { type: PathPrefix, value: / }",
		"        - name: release-name-vibed\n          port: 8080\n",
	)
	if strings.Contains(r, "kind: Gateway\n") || strings.Contains(r, "release-name-vibed-apps") {
		t.Error("render contains a Gateway or the app route although neither was enabled")
	}

	// Ingress and Gateway may be on together during a migration.
	containsAll(t, "with ingress", helmTemplate(t, append(sets, "ingress.enabled=true")...),
		"kind: Ingress", "kind: HTTPRoute",
	)

	// App wildcard hosts: HTTPRoute to Caddy :80 while the Gateway terminates TLS.
	containsAll(t, "apps http", helmTemplate(t, append(sets, "gateway.apps.enabled=true", "controller.domain=apps.example.com")...),
		"kind: HTTPRoute\nmetadata:\n  name: release-name-vibed-apps\n",
		`- "*.apps.example.com"`,
		"        - name: release-name-vibed-caddy\n          port: 80\n",
	)
	// With Caddy's own DNS-01 TLS: TLSRoute (passthrough) to Caddy :443.
	containsAll(t, "apps tls", helmTemplate(t, append(sets, "gateway.apps.enabled=true", "caddy.tls.dns01.enabled=true")...),
		"kind: TLSRoute\nmetadata:\n  name: release-name-vibed-apps\n",
		"        - name: release-name-vibed-caddy\n          port: 443\n",
	)
}

// TestGatewayAPIGuards pins the render failures for a route with nowhere to
// attach, a Gateway without a class, and an app route without Caddy.
func TestGatewayAPIGuards(t *testing.T) {
	cases := []struct {
		sets []string
		want string
	}{
		{[]string{"gateway.enabled=true"}, "gateway.parentRefs is empty"},
		{[]string{"gateway.enabled=true", "gateway.create.enabled=true"}, "gateway.create.gatewayClassName is empty"},
		{[]string{"gateway.enabled=true", "gateway.parentRefs[0].name=eg", "gateway.apps.enabled=true", "caddy.enabled=false"}, "caddy.enabled is false"},
	}
	for _, c := range cases {
		_, stderr, err := helmRender(t, c.sets...)
		if err == nil {
			t.Errorf("%v: render succeeded, want a failure", c.sets)
			continue
		}
		if !strings.Contains(stderr, c.want) {
			t.Errorf("%v: render failed without %q:\n%s", c.sets, c.want, stderr)
		}
	}
}

// TestGatewayAPICreate pins the optional Gateway: routes attach to it when
// parentRefs is empty, and it carries the class and listeners.
func TestGatewayAPICreate(t *testing.T) {
	r := helmTemplate(t, "gateway.enabled=true", "gateway.create.enabled=true", "gateway.create.gatewayClassName=eg")
	containsAll(t, "create", r,
		"kind: Gateway\nmetadata:\n  name: release-name-vibed\n",
		"gatewayClassName: eg",
		"    - name: http\n      port: 80\n      protocol: HTTP\n",
		"  parentRefs:\n    - name: release-name-vibed\n",
	)
}

func TestAppHealthFlagWiring(t *testing.T) {
	out := helmTemplate(t, "controller.appHealth.interval=45s", "controller.appHealth.failureThreshold=5")
	for _, want := range []string{"--app-health-interval=45s", "--app-health-failure-threshold=5", "--app-health-timeout=2s"} {
		if !strings.Contains(out, want) {
			t.Errorf("controller args lack %s", want)
		}
	}
	if strings.Contains(out, "--app-health=false") {
		t.Error("health checks are off by default, want on")
	}
	if out := helmTemplate(t, "controller.appHealth.enabled=false"); !strings.Contains(out, "--app-health=false") {
		t.Error("appHealth.enabled=false does not turn the checks off")
	}
	if strings.Contains(out, "--app-health-builtin") {
		t.Error("checks of sandbox apps are on by default, want off")
	}
	if out := helmTemplate(t, "controller.appHealth.builtin=true"); !strings.Contains(out, "--app-health-builtin=true") {
		t.Error("appHealth.builtin=true does not turn on the checks of sandbox apps")
	}
}

// The workerd image is published per release, so like the loader it must
// follow the chart's version unless a tag is set.
func TestWorkerdImagesFollowChartVersion(t *testing.T) {
	out := helmTemplate(t, "workerd.enabled=true", "workerd.loaderImage.tag=1.2.3")
	if strings.Contains(out, "vibed-project/workerd:dev") || strings.Contains(out, `vibed-project/workerd:"`) {
		t.Error("workerd image does not default to the chart's version")
	}
	out = helmTemplate(t, "workerd.enabled=true", "workerd.image.tag=4.5.6")
	containsAll(t, "workerd image tag override", out, `"ghcr.io/vibed-project/workerd:4.5.6"`)
}

// auth.hived renders into a config the server loads, and stays out of it
// when no hive is listed.
func TestHivedAuthRendersALoadableConfig(t *testing.T) {
	const key = "1eb9dbbbbc047c03fd70604e0071f0987e16b28b757225c11f00415d0e20b1a2"
	out := helmTemplate(t, "auth.enabled=true", "auth.mode=hived",
		"auth.hived.hives[0].name=prod", "auth.hived.hives[0].keys[0]="+key,
		"auth.hived.hives[0].keysURL=http://keeper.hived.svc:8080/.well-known/hived-keys.json",
		"auth.hived.hives[0].keysRefresh=2m")
	cfg := loadRenderedConfig(t, out)
	h := cfg.Auth.Hived
	if cfg.Auth.Mode != "hived" || len(h.Hives) != 1 || h.Hives[0].Name != "prod" || h.Hives[0].Keys[0] != key ||
		h.Hives[0].KeysRefresh != 2*time.Minute || h.Hives[0].KeysURL == "" {
		t.Fatalf("auth.hived = %+v", h)
	}
	if out := helmTemplate(t, "auth.enabled=true", "auth.mode=oidc", "auth.oidc.issuer=https://idp", "auth.oidc.audience=vibed"); strings.Contains(out, "hived:") {
		t.Error("auth.hived rendered without hives")
	}
}

// auth.spiffe mounts the Workload API socket on the API server only, opens
// the mTLS port, and renders a config the server loads. Off by default.
func TestSPIFFEAuthRendering(t *testing.T) {
	if out := helmTemplate(t); strings.Contains(out, "spiffe") {
		t.Error("SPIFFE rendered by default")
	}
	out := helmTemplate(t, "auth.enabled=true", "auth.mode=apikey",
		"auth.spiffe.trustDomain=example.org",
		"auth.spiffe.mtls.enabled=true", "auth.spiffe.mtls.allowedIDs[0]=spiffe://example.org/hived/prod/keeper",
		"auth.spiffe.jwt.audience=vibed", "auth.spiffe.jwt.allowed[0].id=spiffe://example.org/ci/deployer",
		"auth.spiffe.jwt.allowed[0].role=admin")
	containsAll(t, "spiffe", out, "driver: \"csi.spiffe.io\"", "name: spiffe-mtls", "containerPort: 8443", "targetPort: spiffe-mtls")
	if n := strings.Count(out, "name: spiffe-workload-api"); n != 2 {
		t.Errorf("Workload API volume and mount: %d mentions, want 2 (the API server only)", n)
	}
	cfg := loadRenderedConfig(t, out)
	s := cfg.Auth.SPIFFE
	if s.TrustDomain != "example.org" || s.WorkloadAPIAddr != "unix:///spiffe-workload-api/spire-agent.sock" ||
		s.MTLS.Addr != ":8443" || len(s.MTLS.AllowedIDs) != 1 || s.JWT.Audience != "vibed" ||
		len(s.JWT.Allowed) != 1 || s.JWT.Allowed[0].Role != "admin" {
		t.Fatalf("auth.spiffe = %+v", s)
	}
}

// authz.pdp renders into a config the server loads, with the token from a
// Secret; off by default.
func TestPDPRendering(t *testing.T) {
	if out := helmTemplate(t); strings.Contains(out, "pdp:") || strings.Contains(out, "VIBED_AUTHZ_PDP_TOKEN") {
		t.Error("PDP rendered by default")
	}
	out := helmTemplate(t, "authz.pdp.url=https://pdp.example.com", "authz.pdp.cacheTTL=15s", "authz.pdp.tokenSecret=pdp-token")
	containsAll(t, "pdp", out, "name: VIBED_AUTHZ_PDP_TOKEN", "name: pdp-token")
	t.Setenv("VIBED_AUTHZ_PDP_TOKEN", "x")
	cfg := loadRenderedConfig(t, out)
	p := cfg.Authz.PDP
	if p.URL != "https://pdp.example.com" || p.CacheTTL != 15*time.Second || p.Timeout != time.Second || p.Token != "env:VIBED_AUTHZ_PDP_TOKEN" {
		t.Fatalf("authz.pdp = %+v", p)
	}
}

// loadRenderedConfig extracts vibed.yaml from the rendered ConfigMap and loads
// it as the server would (environment overrides and validation included).
func loadRenderedConfig(t *testing.T, render string) *config.Config {
	t.Helper()
	for _, doc := range strings.Split(render, "\n---") {
		var cm struct {
			Kind string            `yaml:"kind"`
			Data map[string]string `yaml:"data"`
		}
		if err := yaml.Unmarshal([]byte(doc), &cm); err != nil || cm.Kind != "ConfigMap" || cm.Data["vibed.yaml"] == "" {
			continue
		}
		path := filepath.Join(t.TempDir(), "vibed.yaml")
		if err := os.WriteFile(path, []byte(cm.Data["vibed.yaml"]), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := config.Load(path)
		if err != nil {
			t.Fatalf("rendered config does not load: %v\n%s", err, cm.Data["vibed.yaml"])
		}
		return cfg
	}
	t.Fatal("no ConfigMap with vibed.yaml in the render")
	return nil
}
