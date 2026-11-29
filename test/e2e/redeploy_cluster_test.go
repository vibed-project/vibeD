//go:build e2ecluster

package e2e

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	ctrlcfg "sigs.k8s.io/controller-runtime/pkg/client/config"

	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// TestClusterRedeployServesNewVersion: a redeploy of a Ready app must replace
// what it serves. Before the fix the API accepted the new version (spec.source
// moved on) but the controller never re-injected, so v1 kept serving. Also
// checks the deploy call waits for the new version instead of returning on
// the previous version's stale Ready.
func TestClusterRedeployServesNewVersion(t *testing.T) {
	base := requireServer(t)
	const name = "e2e-redeploy"
	c := k8sClient(t)
	waitTemplateValid(t, c, "static-nginx", 3*time.Minute)
	t.Cleanup(func() { deleteApp(base, name) })

	deployApp(t, base, name, map[string]string{"index.html": "<!doctype html><h1>redeploy-v1</h1>"})
	v1 := waitObserved(t, name, 120*time.Second)
	waitServes(t, v1, "redeploy-v1")

	deployApp(t, base, name, map[string]string{"index.html": "<!doctype html><h1>redeploy-v2</h1>"})
	// deployApp returns once the API's wait ends. With the fix that is the
	// new generation's Ready, so the CR must already be current here.
	app := &vibedv1.VibedApp{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: name, Namespace: appsNamespace}, app); err != nil {
		t.Fatal(err)
	}
	if app.Generation <= v1.Generation {
		t.Fatalf("redeploy did not change spec (generation %d -> %d)", v1.Generation, app.Generation)
	}
	if app.Status.Phase != vibedv1.PhaseReady || app.Status.ObservedGeneration != app.Generation {
		t.Errorf("deploy returned before v2 was Ready: phase=%q observedGeneration=%d generation=%d",
			app.Status.Phase, app.Status.ObservedGeneration, app.Generation)
	}
	v2 := waitObserved(t, name, 120*time.Second)
	if v2.Status.SandboxRef != v1.Status.SandboxRef {
		t.Logf("note: sandbox changed across redeploy (%s -> %s)", v1.Status.SandboxRef, v2.Status.SandboxRef)
	}

	waitServes(t, v2, "redeploy-v2")
}

// waitServes polls the app until its / contains want. The agent restarts the
// server on inject, so allow it a moment to come back.
func waitServes(t *testing.T, app *vibedv1.VibedApp, want string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		body := fetchApp(t, app)
		if strings.Contains(body, want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("app %s does not serve %q: %q", app.Name, want, body)
		}
		time.Sleep(2 * time.Second)
	}
}

// waitObserved waits until the app is Ready at its current generation.
func waitObserved(t *testing.T, name string, timeout time.Duration) *vibedv1.VibedApp {
	t.Helper()
	c := k8sClient(t)
	deadline := time.Now().Add(timeout)
	app := &vibedv1.VibedApp{}
	for {
		if err := c.Get(context.Background(), types.NamespacedName{Name: name, Namespace: appsNamespace}, app); err == nil &&
			app.Status.Phase == vibedv1.PhaseReady && app.Status.ObservedGeneration == app.Generation {
			return app
		}
		if app.Status.Phase == vibedv1.PhaseFailed {
			t.Fatalf("app %s failed: %+v", name, app.Status.Conditions)
		}
		if time.Now().After(deadline) {
			t.Fatalf("app %s not Ready at generation %d (phase %q, observed %d)",
				name, app.Generation, app.Status.Phase, app.Status.ObservedGeneration)
		}
		time.Sleep(2 * time.Second)
	}
}

// fetchApp GETs / of the app through the API server's service proxy to its
// per-app Service (status.routeTarget is "<svc>.<ns>.svc.cluster.local:<port>").
func fetchApp(t *testing.T, app *vibedv1.VibedApp) string {
	t.Helper()
	host, port, err := net.SplitHostPort(app.Status.RouteTarget)
	if err != nil {
		t.Fatalf("routeTarget %q: %v", app.Status.RouteTarget, err)
	}
	svc := strings.SplitN(host, ".", 2)[0]
	cfg, err := ctrlcfg.GetConfig()
	if err != nil {
		t.Fatalf("kubeconfig: %v", err)
	}
	hc, err := rest.HTTPClientFor(cfg)
	if err != nil {
		t.Fatalf("http client: %v", err)
	}
	hc.Timeout = 10 * time.Second
	url := fmt.Sprintf("%s/api/v1/namespaces/%s/services/%s:%s/proxy/", strings.TrimRight(cfg.Host, "/"), app.Namespace, svc, port)
	resp, err := hc.Get(url)
	if err != nil {
		return "error: " + err.Error()
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK {
		return fmt.Sprintf("HTTP %d: %s", resp.StatusCode, b)
	}
	return string(b)
}
