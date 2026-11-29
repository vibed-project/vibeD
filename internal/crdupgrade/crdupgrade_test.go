package crdupgrade

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/vibed-project/vibeD/crds"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// TestEmbeddedCRDsLoad: the embedded manifests parse, and the Helm chart's
// copy is byte-identical (Helm installs one, the controller upgrades to the
// other; drift would make them fight).
func TestEmbeddedCRDsLoad(t *testing.T) {
	got, err := Load(crds.FS)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) == 0 {
		t.Fatal("no embedded CRDs")
	}
	names, _ := filepath.Glob("../../crds/*.yaml")
	for _, n := range names {
		a, _ := os.ReadFile(n)
		b, err := os.ReadFile(filepath.Join("../../deploy/helm/vibed/crds", filepath.Base(n)))
		if err != nil {
			t.Errorf("chart is missing %s: %v", filepath.Base(n), err)
			continue
		}
		if string(a) != string(b) {
			t.Errorf("deploy/helm/vibed/crds/%s differs from crds/; copy it after `make manifests`", filepath.Base(n))
		}
	}
}

func TestLoadRejectsNonCRD(t *testing.T) {
	fsys := fstest.MapFS{"x.yaml": {Data: []byte("apiVersion: v1\nkind: ConfigMap\nmetadata: {name: x}\n")}}
	if _, err := Load(fsys); err == nil {
		t.Fatal("want an error for a non-CRD manifest")
	}
}

func crd(name, desc string, gen int64) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{
		"spec": map[string]any{"group": "vibed.dev", "description": desc},
	}}
	u.SetGroupVersionKind(CRDGVK)
	u.SetName(name)
	u.SetGeneration(gen)
	return u
}

func newScheme() *runtime.Scheme {
	s := runtime.NewScheme()
	s.AddKnownTypeWithName(CRDGVK, &unstructured.Unstructured{})
	s.AddKnownTypeWithName(CRDGVK.GroupVersion().WithKind(CRDGVK.Kind+"List"), &unstructured.UnstructuredList{})
	return s
}

// apiServerLike makes Update behave like the API server for CRDs: generation
// moves only when spec changes, and a dry run persists nothing. The fake
// client does neither on its own.
func apiServerLike(t *testing.T, writes *int) interceptor.Funcs {
	return interceptor.Funcs{
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			u := obj.(*unstructured.Unstructured)
			cur := &unstructured.Unstructured{}
			cur.SetGroupVersionKind(CRDGVK)
			if err := c.Get(ctx, client.ObjectKeyFromObject(u), cur); err != nil {
				return err
			}
			if !equalJSON(t, cur.Object["spec"], u.Object["spec"]) {
				u.SetGeneration(cur.GetGeneration() + 1)
			}
			uo := &client.UpdateOptions{}
			uo.ApplyOptions(opts)
			if len(uo.DryRun) > 0 {
				return nil
			}
			*writes++
			return c.Update(ctx, u)
		},
	}
}

func equalJSON(t *testing.T, a, b any) bool {
	t.Helper()
	ua := &unstructured.Unstructured{Object: map[string]any{"v": a}}
	ub := &unstructured.Unstructured{Object: map[string]any{"v": b}}
	ja, _ := ua.MarshalJSON()
	jb, _ := ub.MarshalJSON()
	return string(ja) == string(jb)
}

func TestUpgradeReplacesStaleSpec(t *testing.T) {
	writes := 0
	c := fake.NewClientBuilder().WithScheme(newScheme()).
		WithObjects(crd("vibedapps.vibed.dev", "old schema", 3)).
		WithInterceptorFuncs(apiServerLike(t, &writes)).Build()

	want := []*unstructured.Unstructured{crd("vibedapps.vibed.dev", "new schema", 0)}
	res, err := Upgrade(context.Background(), c, want, quiet)
	if err != nil {
		t.Fatal(err)
	}
	if res["vibedapps.vibed.dev"] != Updated || writes != 1 {
		t.Fatalf("result=%v writes=%d, want updated once", res, writes)
	}
	live := &unstructured.Unstructured{}
	live.SetGroupVersionKind(CRDGVK)
	_ = c.Get(context.Background(), client.ObjectKey{Name: "vibedapps.vibed.dev"}, live)
	if d, _, _ := unstructured.NestedString(live.Object, "spec", "description"); d != "new schema" {
		t.Errorf("spec.description=%q after upgrade", d)
	}

	// Second start: nothing to do, no write.
	res, err = Upgrade(context.Background(), c, want, quiet)
	if err != nil || res["vibedapps.vibed.dev"] != Unchanged || writes != 1 {
		t.Fatalf("second run: result=%v err=%v writes=%d, want unchanged with no write", res, err, writes)
	}
}

func TestUpgradeNeverCreates(t *testing.T) {
	c := fake.NewClientBuilder().WithScheme(newScheme()).Build()
	res, err := Upgrade(context.Background(), c, []*unstructured.Unstructured{crd("vibedapps.vibed.dev", "x", 0)}, quiet)
	if err != nil || res["vibedapps.vibed.dev"] != Missing {
		t.Fatalf("result=%v err=%v, want missing", res, err)
	}
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(CRDGVK.GroupVersion().WithKind(CRDGVK.Kind + "List"))
	_ = c.List(context.Background(), list)
	if len(list.Items) != 0 {
		t.Fatal("Upgrade created a CRD")
	}
}

func TestUpgradeForbiddenIsNotAnError(t *testing.T) {
	gr := schema.GroupResource{Group: "apiextensions.k8s.io", Resource: "customresourcedefinitions"}
	for _, verb := range []string{"get", "update"} {
		t.Run(verb, func(t *testing.T) {
			f := interceptor.Funcs{}
			if verb == "get" {
				f.Get = func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
					return apierrors.NewForbidden(gr, "vibedapps.vibed.dev", nil)
				}
			} else {
				f.Update = func(context.Context, client.WithWatch, client.Object, ...client.UpdateOption) error {
					return apierrors.NewForbidden(gr, "vibedapps.vibed.dev", nil)
				}
			}
			c := fake.NewClientBuilder().WithScheme(newScheme()).
				WithObjects(crd("vibedapps.vibed.dev", "old", 1)).WithInterceptorFuncs(f).Build()
			res, err := Upgrade(context.Background(), c, []*unstructured.Unstructured{crd("vibedapps.vibed.dev", "new", 0)}, quiet)
			if err != nil || res["vibedapps.vibed.dev"] != Forbidden {
				t.Fatalf("result=%v err=%v, want forbidden", res, err)
			}
		})
	}
}
