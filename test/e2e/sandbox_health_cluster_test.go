//go:build e2ecluster

package e2e

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// TestClusterSandboxHealth: a static site whose process dies is reported
// unavailable, keeps its phase and route, and is available again after a
// redeploy. Needs controller.appHealth.builtin (values-e2e.yaml) and kubectl;
// opt in with VIBED_E2E_SANDBOX_HEALTH=1.
func TestClusterSandboxHealth(t *testing.T) {
	if os.Getenv("VIBED_E2E_SANDBOX_HEALTH") != "1" {
		t.Skip("set VIBED_E2E_SANDBOX_HEALTH=1 (chart installed with controller.appHealth.builtin)")
	}
	base := requireServer(t)
	c := k8sClient(t)
	waitTemplateValid(t, c, "static", 3*time.Minute)
	const name = "e2e-sandbox-health"
	t.Cleanup(func() { deleteApp(base, name) })

	deployApp(t, base, name, map[string]string{"index.html": "<!doctype html><h1>health-v1</h1>"})
	app := waitObserved(t, name, 2*time.Minute)
	waitAvailable(t, c, name, metav1.ConditionTrue, 2*time.Minute)

	// Kill the app's process (Caddy) inside its pod; vibed-agent stays up.
	pod := podWithIP(t, c, app.Status.PodIP)
	if out, err := exec.Command("kubectl", "exec", "-n", appsNamespace, pod, "--", "pkill", "-9", "caddy").CombinedOutput(); err != nil {
		t.Fatalf("kill caddy in %s: %v: %s", pod, err, out)
	}
	down := waitAvailable(t, c, name, metav1.ConditionFalse, 2*time.Minute)
	if down.Status.Phase != vibedv1.PhaseReady || down.Status.URL == "" {
		t.Errorf("phase %q, url %q; want Ready with its URL kept", down.Status.Phase, down.Status.URL)
	}
	if r := meta.FindStatusCondition(down.Status.Conditions, vibedv1.ConditionAvailable).Reason; r != "ProcessFailed" && r != "ProcessExited" {
		t.Errorf("reason %q, want ProcessFailed or ProcessExited", r)
	}
	if st := apiApp(t, base, name); st.Available == nil || *st.Available || st.Reason == "" {
		t.Errorf("HTTP API: %+v; want available=false with a reason", st)
	}

	deployApp(t, base, name, map[string]string{"index.html": "<!doctype html><h1>health-v2</h1>"})
	waitObserved(t, name, 2*time.Minute)
	up := waitAvailable(t, c, name, metav1.ConditionTrue, 2*time.Minute)
	waitServes(t, up, "health-v2")
}

// waitAvailable waits until the app's Available condition has status want.
func waitAvailable(t *testing.T, c client.Client, name string, want metav1.ConditionStatus, timeout time.Duration) *vibedv1.VibedApp {
	t.Helper()
	app := &vibedv1.VibedApp{}
	for deadline := time.Now().Add(timeout); ; time.Sleep(2 * time.Second) {
		if err := c.Get(context.Background(), types.NamespacedName{Name: name, Namespace: appsNamespace}, app); err == nil {
			if cond := meta.FindStatusCondition(app.Status.Conditions, vibedv1.ConditionAvailable); cond != nil && cond.Status == want {
				return app
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("app %s: Available never became %s: %+v", name, want, app.Status.Conditions)
		}
	}
}

func podWithIP(t *testing.T, c client.Client, ip string) string {
	t.Helper()
	var pods corev1.PodList
	if err := c.List(context.Background(), &pods, client.InNamespace(appsNamespace)); err != nil {
		t.Fatal(err)
	}
	for _, p := range pods.Items {
		if p.Status.PodIP == ip && p.DeletionTimestamp == nil {
			return p.Name
		}
	}
	t.Fatalf("no pod with IP %s", ip)
	return ""
}

type apiAppStatus struct {
	Available *bool  `json:"available"`
	Reason    string `json:"reason"`
	Message   string `json:"message"`
}

func apiApp(t *testing.T, base, name string) apiAppStatus {
	t.Helper()
	resp, err := http.Get(base + "/v1/apps/" + name)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var st apiAppStatus
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("GET /v1/apps/%s: %v: %s", name, err, raw)
	}
	return st
}
