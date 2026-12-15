//go:build e2ecluster

package e2e

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
)

// TestClusterWorkerd runs worker apps on a real workerd: they serve at their
// public URL, a redeploy serves the new code, and an app serves again after
// its workerd pod was replaced. Needs workerd.enabled (values-e2e-workerd.yaml);
// opt in with VIBED_E2E_WORKERD=1.
func TestClusterWorkerd(t *testing.T) {
	if os.Getenv("VIBED_E2E_WORKERD") != "1" {
		t.Skip("set VIBED_E2E_WORKERD=1 (chart installed with workerd.enabled)")
	}
	base := requireServer(t)
	c := k8sClient(t)
	ctx := context.Background()

	worker := func(body string) map[string]string {
		return map[string]string{"worker.js": `export default { async fetch() { return new Response("` + body + `") } }`}
	}
	const one, two = "e2e-worker-one", "e2e-worker-two"
	t.Cleanup(func() { deleteApp(base, one); deleteApp(base, two) })

	deployApp(t, base, one, worker("one-v1"))
	deployApp(t, base, two, worker("two-v1"))
	app := waitObserved(t, one, 2*time.Minute)
	other := waitObserved(t, two, 2*time.Minute)
	waitURLServes(t, app.Status.URL, "one-v1", time.Minute)
	waitURLServes(t, other.Status.URL, "two-v1", time.Minute)

	deployApp(t, base, one, worker("one-v2"))
	app = waitObserved(t, one, 2*time.Minute)
	waitURLServes(t, app.Status.URL, "one-v2", time.Minute)
	waitURLServes(t, other.Status.URL, "two-v1", time.Minute)

	// routeTarget is "<pod>.<service>.<namespace>.svc.cluster.local:<port>".
	// A replaced pod starts with no scripts, so the controller must redeploy.
	host := strings.SplitN(app.Status.RouteTarget, ".", 4)
	if len(host) < 4 {
		t.Fatalf("unexpected routeTarget %q", app.Status.RouteTarget)
	}
	key := types.NamespacedName{Name: host[0], Namespace: host[2]}
	pod := &corev1.Pod{}
	if err := c.Get(ctx, key, pod); err != nil {
		t.Fatalf("workerd pod: %v", err)
	}
	old := pod.UID
	if err := c.Delete(ctx, pod); err != nil {
		t.Fatalf("delete workerd pod: %v", err)
	}
	// Wait for the replacement, or the old pod could still answer.
	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(time.Second) {
		pod = &corev1.Pod{}
		if err := c.Get(ctx, key, pod); err == nil && pod.UID != old {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("workerd pod %s was not replaced", key)
		}
	}
	waitURLServes(t, app.Status.URL, "one-v2", 3*time.Minute)
	waitURLServes(t, other.Status.URL, "two-v1", 3*time.Minute)
}

// waitURLServes polls an app's public URL until it answers 200 with want.
// VIBED_E2E_INGRESS overrides the address to connect to, for clusters whose
// ingress isn't on localhost:80.
func waitURLServes(t *testing.T, appURL, want string, timeout time.Duration) {
	t.Helper()
	u, err := url.Parse(appURL)
	if err != nil || u.Host == "" {
		t.Fatalf("app URL %q: %v", appURL, err)
	}
	host := u.Host
	u.Host = "localhost"
	if a := os.Getenv("VIBED_E2E_INGRESS"); a != "" {
		u.Host = a
	}
	hc := &http.Client{Timeout: 10 * time.Second}
	last := ""
	for deadline := time.Now().Add(timeout); ; time.Sleep(time.Second) {
		req, err := http.NewRequest(http.MethodGet, u.String(), nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host
		if resp, err := hc.Do(req); err != nil {
			last = err.Error()
		} else {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
			resp.Body.Close()
			last = resp.Status + ": " + string(b)
			if resp.StatusCode == http.StatusOK && string(b) == want {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s does not serve %q within %s: %s", appURL, want, timeout, last)
		}
	}
}
