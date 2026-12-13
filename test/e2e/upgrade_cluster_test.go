//go:build e2ecluster

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/vibed-project/vibeD/crds"
	"github.com/vibed-project/vibeD/internal/crdupgrade"
	"github.com/vibed-project/vibeD/internal/templatevalidate"
	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// The upgrade E2E runs in two phases around a `helm upgrade`, driven by the
// "upgrade" job in .github/workflows/e2e-cluster.yaml:
//
//  1. VIBED_E2E_UPGRADE_PHASE=deploy against the PREVIOUS release (installed
//     from its published chart and images): deploy two apps, wait until they
//     serve, and record what they run on in VIBED_E2E_UPGRADE_STATE.
//  2. The workflow stops the old controller and zeroes one app's
//     status.observedGeneration, as a controller that predates the field
//     would have left it, then `helm upgrade`s to the chart and images built
//     from this commit.
//  3. VIBED_E2E_UPGRADE_PHASE=verify: the CRDs carry this build's schema, both
//     apps are still Ready on the same pods with no restart, still serve, and
//     can still be redeployed.
//
// Without VIBED_E2E_UPGRADE_PHASE the test skips, so `make e2e-cluster` on an
// ordinary install is unaffected.

const (
	upgradeAppKeep   = "e2e-upgrade-keep"   // observedGeneration left as the old controller wrote it
	upgradeAppLegacy = "e2e-upgrade-legacy" // observedGeneration zeroed before the upgrade
)

// upgradeApp is what the deploy phase records about one app.
type upgradeApp struct {
	Name        string            `json:"name"`
	Marker      string            `json:"marker"`
	Generation  int64             `json:"generation"`
	SandboxRef  string            `json:"sandboxRef"`
	RouteTarget string            `json:"routeTarget"`
	ReadySince  string            `json:"readySince"` // Ready condition lastTransitionTime
	Pods        map[string]string `json:"pods"`       // pod UID -> name
	Restarts    map[string]int32  `json:"restarts"`   // pod UID -> summed container restarts
}

type upgradeState struct {
	Apps []upgradeApp `json:"apps"`
	// CRDsDrifted records that the previous release's CRDs differed from this
	// build's before the upgrade, i.e. that the CRD check is not vacuous.
	CRDsDrifted bool `json:"crdsDrifted"`
}

func upgradePhase(t *testing.T) (phase, stateFile string) {
	t.Helper()
	phase = os.Getenv("VIBED_E2E_UPGRADE_PHASE")
	if phase == "" {
		t.Skip("VIBED_E2E_UPGRADE_PHASE not set; the upgrade E2E only runs in the upgrade CI job")
	}
	stateFile = os.Getenv("VIBED_E2E_UPGRADE_STATE")
	if stateFile == "" {
		t.Fatal("VIBED_E2E_UPGRADE_STATE must name the file that carries state between phases")
	}
	return phase, stateFile
}

func TestClusterUpgrade(t *testing.T) {
	phase, stateFile := upgradePhase(t)
	switch phase {
	case "deploy":
		upgradeDeploy(t, stateFile)
	case "verify":
		upgradeVerify(t, stateFile)
	default:
		t.Fatalf("unknown VIBED_E2E_UPGRADE_PHASE %q (want deploy or verify)", phase)
	}
}

func upgradeDeploy(t *testing.T, stateFile string) {
	base := requireServer(t)
	c := k8sClient(t)
	// The previous release may still name the static pool "static-nginx".
	waitTemplateValid(t, c, staticSlot(t, c), 4*time.Minute)

	var st upgradeState
	if drift := crdDrift(t, c); len(drift) > 0 {
		st.CRDsDrifted = true
		t.Logf("previous release's CRDs differ from this build: %v", drift)
	}
	for _, name := range []string{upgradeAppKeep, upgradeAppLegacy} {
		marker := "upgrade-v1-" + name
		deployApp(t, base, name, map[string]string{"index.html": "<!doctype html><h1>" + marker + "</h1>"})
		app := waitObserved(t, name, 3*time.Minute)
		waitServes(t, app, marker)
		rec := snapshotApp(t, c, app)
		rec.Marker = marker
		st.Apps = append(st.Apps, rec)
		t.Logf("%s Ready at generation %d on %s (pods %v)", name, rec.Generation, rec.SandboxRef, rec.Pods)
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stateFile, raw, 0o644); err != nil {
		t.Fatalf("write state: %v", err)
	}
}

func upgradeVerify(t *testing.T, stateFile string) {
	base := requireServer(t)
	c := k8sClient(t)
	raw, err := os.ReadFile(stateFile)
	if err != nil {
		t.Fatalf("read state from the deploy phase: %v", err)
	}
	var st upgradeState
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("parse state: %v", err)
	}
	if len(st.Apps) == 0 {
		t.Fatal("state has no apps")
	}

	// Helm never upgrades crds/; the controller replaces the CRD spec at
	// startup (--upgrade-crds). The installed schema must now match this
	// build's, or the API server would prune the new fields.
	t.Run("CRDsUpgraded", func(t *testing.T) {
		if !st.CRDsDrifted {
			t.Log("note: the previous release's CRDs already matched this build, so this only checks they still do")
		}
		waitCRDsCurrent(t, c, 2*time.Minute)
	})

	for _, before := range st.Apps {
		t.Run("Adopted/"+before.Name, func(t *testing.T) {
			// The new controller must settle the app at its existing generation
			// (adopting it when observedGeneration was 0) without re-injecting.
			app := waitObserved(t, before.Name, 3*time.Minute)
			after := snapshotApp(t, c, app)

			if after.Generation != before.Generation {
				t.Errorf("generation changed across the upgrade: %d -> %d", before.Generation, after.Generation)
			}
			if after.SandboxRef != before.SandboxRef {
				t.Errorf("sandbox changed across the upgrade: %s -> %s", before.SandboxRef, after.SandboxRef)
			}
			if after.ReadySince != before.ReadySince {
				t.Errorf("Ready condition transitioned during the upgrade (lastTransitionTime %s -> %s): the app was restarted",
					before.ReadySince, after.ReadySince)
			}
			if !sameKeys(before.Pods, after.Pods) {
				t.Errorf("serving pods replaced: %v -> %v", before.Pods, after.Pods)
			}
			for uid, n := range before.Restarts {
				if m, ok := after.Restarts[uid]; ok && m != n {
					t.Errorf("pod %s restarted %d time(s) during the upgrade", before.Pods[uid], m-n)
				}
			}
			waitServes(t, app, before.Marker)
		})
	}

	// An adopted app must still be manageable: a redeploy re-injects and
	// serves the new version. If adoption recorded the wrong generation, the
	// controller would either skip this re-inject or have restarted the app.
	t.Run("RedeployAfterUpgrade", func(t *testing.T) {
		name := upgradeAppLegacy
		prev := mustGetApp(t, c, name)
		marker := "upgrade-v2-" + name
		deployApp(t, base, name, map[string]string{"index.html": "<!doctype html><h1>" + marker + "</h1>"})
		app := waitObserved(t, name, 3*time.Minute)
		if app.Generation <= prev.Generation {
			t.Fatalf("redeploy did not change spec (generation %d -> %d)", prev.Generation, app.Generation)
		}
		waitServes(t, app, marker)
	})

	t.Cleanup(func() {
		for _, a := range st.Apps {
			deleteApp(base, a.Name)
		}
	})
}

// staticSlot is the name of the installed static-site pool: "static", or
// "static-nginx" on a release from before the rename.
func staticSlot(t *testing.T, c client.Client) string {
	t.Helper()
	tmpl := &unstructured.Unstructured{}
	tmpl.SetGroupVersionKind(templatevalidate.SandboxTemplateGVK)
	err := c.Get(context.Background(), types.NamespacedName{Name: vibedv1.TemplateStatic, Namespace: appsNamespace}, tmpl)
	if err == nil {
		return vibedv1.TemplateStatic
	}
	if !apierrors.IsNotFound(err) {
		t.Fatalf("get SandboxTemplate %s: %v", vibedv1.TemplateStatic, err)
	}
	return vibedv1.TemplateStaticNginx
}

// snapshotApp records the identity of what serves app: its generation,
// sandbox, Ready transition time, and the pods behind its Service.
func snapshotApp(t *testing.T, c client.Client, app *vibedv1.VibedApp) upgradeApp {
	t.Helper()
	rec := upgradeApp{
		Name:        app.Name,
		Generation:  app.Generation,
		SandboxRef:  app.Status.SandboxRef,
		RouteTarget: app.Status.RouteTarget,
		Pods:        map[string]string{},
		Restarts:    map[string]int32{},
	}
	if cond := meta.FindStatusCondition(app.Status.Conditions, vibedv1.ConditionReady); cond != nil {
		rec.ReadySince = cond.LastTransitionTime.UTC().Format(time.RFC3339)
	}
	for _, p := range servingPods(t, c, app) {
		rec.Pods[string(p.UID)] = p.Name
		var n int32
		for _, cs := range p.Status.ContainerStatuses {
			n += cs.RestartCount
		}
		rec.Restarts[string(p.UID)] = n
	}
	if len(rec.Pods) == 0 {
		t.Fatalf("no pods behind %s's Service (routeTarget %q)", app.Name, app.Status.RouteTarget)
	}
	return rec
}

// servingPods lists the pods selected by the app's per-app Service
// (status.routeTarget is "<svc>.<ns>.svc.cluster.local:<port>").
func servingPods(t *testing.T, c client.Client, app *vibedv1.VibedApp) []corev1.Pod {
	t.Helper()
	host, _, err := net.SplitHostPort(app.Status.RouteTarget)
	if err != nil {
		t.Fatalf("routeTarget %q: %v", app.Status.RouteTarget, err)
	}
	svcName := strings.SplitN(host, ".", 2)[0]
	ctx := context.Background()
	svc := &corev1.Service{}
	if err := c.Get(ctx, types.NamespacedName{Name: svcName, Namespace: app.Namespace}, svc); err != nil {
		t.Fatalf("get service %s: %v", svcName, err)
	}
	if len(svc.Spec.Selector) == 0 {
		t.Fatalf("service %s has no selector", svcName)
	}
	pods := &corev1.PodList{}
	if err := c.List(ctx, pods, client.InNamespace(app.Namespace), client.MatchingLabels(svc.Spec.Selector)); err != nil {
		t.Fatalf("list pods for %s: %v", svcName, err)
	}
	out := pods.Items[:0]
	for _, p := range pods.Items {
		if p.DeletionTimestamp == nil {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// crdDrift lists every CRD (and version) whose installed schema differs from
// the one embedded in this build (crds.FS, the same files the controller's
// --upgrade-crds applies). An empty result means the cluster is current.
func crdDrift(t *testing.T, c client.Client) []string {
	t.Helper()
	want, err := crdupgrade.Load(crds.FS)
	if err != nil {
		t.Fatalf("load embedded CRDs: %v", err)
	}
	var drift []string
	for _, w := range want {
		got := &unstructured.Unstructured{}
		got.SetGroupVersionKind(crdupgrade.CRDGVK)
		if err := c.Get(context.Background(), types.NamespacedName{Name: w.GetName()}, got); err != nil {
			// Helm installs crds/ only on first install, and the controller
			// never creates a CRD, so a CRD newer than the installed release
			// (vibedjobs) stays absent until the operator applies it. Only
			// vibedapps must exist.
			if apierrors.IsNotFound(err) && w.GetName() != "vibedapps.vibed.dev" {
				t.Logf("%s is not installed (an operator applies it on upgrade)", w.GetName())
				continue
			}
			drift = append(drift, fmt.Sprintf("%s: %v", w.GetName(), err))
			continue
		}
		installed := versionSchemas(t, got)
		for name, schema := range versionSchemas(t, w) {
			if !reflect.DeepEqual(installed[name], schema) {
				drift = append(drift, w.GetName()+"/"+name)
			}
		}
	}
	sort.Strings(drift)
	return drift
}

// versionSchemas maps each version name to its openAPIV3Schema, normalized
// through JSON so YAML-decoded and API-decoded numbers compare equal.
func versionSchemas(t *testing.T, crd *unstructured.Unstructured) map[string]any {
	t.Helper()
	versions, _, err := unstructured.NestedSlice(crd.Object, "spec", "versions")
	if err != nil {
		t.Fatalf("%s: spec.versions: %v", crd.GetName(), err)
	}
	out := map[string]any{}
	for _, v := range versions {
		vm, ok := v.(map[string]any)
		if !ok {
			continue
		}
		name, _, _ := unstructured.NestedString(vm, "name")
		schema, _, _ := unstructured.NestedFieldNoCopy(vm, "schema", "openAPIV3Schema")
		raw, err := json.Marshal(schema)
		if err != nil {
			t.Fatalf("%s/%s: %v", crd.GetName(), name, err)
		}
		var norm any
		if err := json.Unmarshal(raw, &norm); err != nil {
			t.Fatalf("%s/%s: %v", crd.GetName(), name, err)
		}
		out[name] = norm
	}
	return out
}

// waitCRDsCurrent waits for the controller to bring every vibeD CRD to this
// build's schema.
func waitCRDsCurrent(t *testing.T, c client.Client, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		drift := crdDrift(t, c)
		if len(drift) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("CRDs not upgraded to this build's schema within %s: %v", timeout, drift)
		}
		time.Sleep(3 * time.Second)
	}
}

func mustGetApp(t *testing.T, c client.Client, name string) *vibedv1.VibedApp {
	t.Helper()
	app := &vibedv1.VibedApp{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: name, Namespace: appsNamespace}, app); err != nil {
		t.Fatalf("get app %s: %v", name, err)
	}
	return app
}

func sameKeys(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if _, ok := b[k]; !ok {
			return false
		}
	}
	return true
}
