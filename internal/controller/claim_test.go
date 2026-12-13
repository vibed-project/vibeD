package controller

import (
	"context"
	"errors"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/vibed-project/vibeD/internal/templatevalidate"
	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// sandboxTemplateObj is a minimal SandboxTemplate for the claim tests — its
// presence is what EnsureClaim's fail-fast check requires.
func sandboxTemplateObj(name, ns string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(templatevalidate.SandboxTemplateGVK)
	u.SetName(name)
	u.SetNamespace(ns)
	return u
}

// newFakeClient builds a fake controller-runtime client that knows the
// VibedApp scheme plus enough about the unstructured SandboxClaim GVK to
// store and retrieve claims.
func newFakeClient(t *testing.T, objects ...client.Object) client.Client {
	t.Helper()
	s := newScheme(t)
	return fake.NewClientBuilder().
		WithScheme(s).
		WithObjects(objects...).
		WithStatusSubresource(&vibedv1.VibedApp{}).
		Build()
}

func newSandboxClaimer(c client.Client) *SandboxClaimer {
	return &SandboxClaimer{Client: c, PoolNamespace: "vibed-pools"}
}

// TestEnsureClaimCreatesWhenMissing verifies the first EnsureClaim call
// creates the SandboxClaim and returns not-bound (the new claim has no
// status yet).
func TestEnsureClaimCreatesWhenMissing(t *testing.T) {
	app := validApp("create-me")
	c := newFakeClient(t, app, sandboxTemplateObj("node-24", "default"))
	cl := newSandboxClaimer(c)

	bound, ref, ip, err := cl.EnsureClaim(context.Background(), app)
	if err != nil {
		t.Fatalf("EnsureClaim: %v", err)
	}
	if bound {
		t.Errorf("bound should be false for a freshly created claim")
	}
	if ref != "" || ip != "" {
		t.Errorf("bound=false case must return empty ref/ip, got ref=%q ip=%q", ref, ip)
	}

	// Verify the claim actually got written.
	got := newClaim()
	if err := c.Get(context.Background(), types.NamespacedName{Name: app.Name, Namespace: app.Namespace}, got); err != nil {
		t.Fatalf("get created claim: %v", err)
	}
	if k := got.GetKind(); k != "SandboxClaim" {
		t.Errorf("created kind=%q want SandboxClaim", k)
	}
	if labels := got.GetLabels(); labels["vibed.dev/template"] != "node-24" {
		t.Errorf("template label missing/wrong: %v", labels)
	}
	wp, _, _ := unstructured.NestedString(got.Object, "spec", "warmPoolRef", "name")
	if wp != "node-24" {
		t.Errorf("spec.warmPoolRef.name = %q want node-24", wp)
	}
}

// TestEnsureClaimResolvesDeprecatedTemplate: an app that still names the
// deprecated static-nginx template claims from the "static" pool, the only
// one the chart renders since the rename.
func TestEnsureClaimResolvesDeprecatedTemplate(t *testing.T) {
	app := validApp("old-name")
	app.Spec.Runtime = vibedv1.Runtime{Lane: vibedv1.LaneFast, Template: "static-nginx"}
	c := newFakeClient(t, app, sandboxTemplateObj("static", "default"))
	cl := newSandboxClaimer(c)

	if _, _, _, err := cl.EnsureClaim(context.Background(), app); err != nil {
		t.Fatalf("EnsureClaim: %v", err)
	}
	got := newClaim()
	if err := c.Get(context.Background(), types.NamespacedName{Name: app.Name, Namespace: app.Namespace}, got); err != nil {
		t.Fatalf("get created claim: %v", err)
	}
	if wp, _, _ := unstructured.NestedString(got.Object, "spec", "warmPoolRef", "name"); wp != "static" {
		t.Errorf("spec.warmPoolRef.name = %q want static", wp)
	}
	if l := got.GetLabels()["vibed.dev/template"]; l != "static" {
		t.Errorf("template label = %q want static", l)
	}
}

// TestEnsureClaimKeepsClaimFromRenamedPool: an app claimed from the
// static-nginx pool before an upgrade keeps its bound claim once only the
// renamed "static" pool exists, so a Ready app is not failed or restarted.
func TestEnsureClaimKeepsClaimFromRenamedPool(t *testing.T) {
	app := validApp("upgraded")
	app.Spec.Runtime = vibedv1.Runtime{Lane: vibedv1.LaneFast, Template: "static-nginx"}
	preBound := &unstructured.Unstructured{}
	preBound.SetGroupVersionKind(SandboxClaimGVK)
	preBound.SetName(app.Name)
	preBound.SetNamespace(app.Namespace)
	_ = unstructured.SetNestedMap(preBound.Object, map[string]any{
		"warmPoolRef": map[string]any{"name": "static-nginx"},
	}, "spec")
	_ = unstructured.SetNestedMap(preBound.Object, map[string]any{
		"sandbox": map[string]any{"name": "static-nginx-abcde", "podIPs": []any{"10.0.0.7"}},
	}, "status")
	c := newFakeClient(t, app, preBound, sandboxTemplateObj("static", "default"))

	bound, ref, ip, err := newSandboxClaimer(c).EnsureClaim(context.Background(), app)
	if err != nil {
		t.Fatalf("EnsureClaim: %v", err)
	}
	if !bound || ref != "static-nginx-abcde" || ip != "10.0.0.7" {
		t.Errorf("got bound=%v ref=%q ip=%q, want the existing claim's sandbox", bound, ref, ip)
	}
}

// TestEnsureClaimIsIdempotent makes sure a second EnsureClaim doesn't
// create a duplicate and doesn't fall over when the claim already exists.
func TestEnsureClaimIsIdempotent(t *testing.T) {
	app := validApp("idempotent")
	c := newFakeClient(t, app, sandboxTemplateObj("node-24", "default"))
	cl := newSandboxClaimer(c)

	for i := 0; i < 3; i++ {
		bound, _, _, err := cl.EnsureClaim(context.Background(), app)
		if err != nil {
			t.Fatalf("iteration %d: %v", i, err)
		}
		if bound {
			t.Errorf("iteration %d: claim is still unbound, bound should be false", i)
		}
	}
	// Exactly one claim in the namespace.
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(SandboxClaimGVK)
	if err := c.List(context.Background(), list, client.InNamespace(app.Namespace)); err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list.Items) != 1 {
		t.Errorf("expected exactly 1 SandboxClaim, got %d", len(list.Items))
	}
}

// TestEnsureClaimReportsBoundOnceStatusPopulated verifies the read path:
// once agent-sandbox writes .status.sandbox.{name,podIPs[0]}, the claimer
// surfaces (bound=true, sandboxRef, podIP).
func TestEnsureClaimReportsBoundOnceStatusPopulated(t *testing.T) {
	app := validApp("bound-app")
	// Pre-create a claim with a populated status, simulating agent-sandbox
	// having bound a pod. ResourceVersion is required by the fake client.
	preBound := &unstructured.Unstructured{}
	preBound.SetGroupVersionKind(SandboxClaimGVK)
	preBound.SetName(app.Name)
	preBound.SetNamespace(app.Namespace)
	preBound.SetOwnerReferences([]metav1.OwnerReference{
		{APIVersion: vibedv1.GroupVersion.String(), Kind: "VibedApp", Name: app.Name, UID: app.UID},
	})
	_ = unstructured.SetNestedMap(preBound.Object, map[string]any{
		"warmPoolRef": map[string]any{"name": "node-24"},
	}, "spec")
	_ = unstructured.SetNestedMap(preBound.Object, map[string]any{
		"sandbox": map[string]any{
			"name":   "sb-abc123",
			"podIPs": []any{"10.0.0.42", "fd00::1"},
		},
	}, "status")

	c := newFakeClient(t, app, preBound, sandboxTemplateObj("node-24", "default"))
	cl := newSandboxClaimer(c)

	bound, ref, ip, err := cl.EnsureClaim(context.Background(), app)
	if err != nil {
		t.Fatalf("EnsureClaim: %v", err)
	}
	if !bound {
		t.Errorf("bound should be true once status.sandbox.{name,podIPs[0]} is populated")
	}
	if ref != "sb-abc123" {
		t.Errorf("sandboxRef = %q want sb-abc123", ref)
	}
	if ip != "10.0.0.42" {
		t.Errorf("podIP = %q want 10.0.0.42 (first podIP)", ip)
	}
}

// TestEnsureClaimFailsWhenTemplateMissing: a slot with no SandboxTemplate
// (e.g. a classifier destination like "spin" that isn't deployed) fails fast
// with ErrTemplateNotFound instead of creating a claim that never binds.
func TestEnsureClaimFailsWhenTemplateMissing(t *testing.T) {
	app := validApp("no-pool") // template node-24, but none seeded
	c := newFakeClient(t, app)
	cl := newSandboxClaimer(c)

	_, _, _, err := cl.EnsureClaim(context.Background(), app)
	if !errors.Is(err, ErrTemplateNotFound) {
		t.Fatalf("expected ErrTemplateNotFound, got %v", err)
	}
	// No claim should have been created.
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(SandboxClaimGVK)
	_ = c.List(context.Background(), list, client.InNamespace(app.Namespace))
	if len(list.Items) != 0 {
		t.Errorf("expected no SandboxClaim, got %d", len(list.Items))
	}
}

// TestEnsureClaimRequiresTemplate refuses to claim if the VibedApp doesn't
// specify a template — the classifier should have set one, and a missing
// value is a programmer error worth surfacing as an error rather than
// silently picking a default.
func TestEnsureClaimRequiresTemplate(t *testing.T) {
	app := validApp("no-template")
	app.Spec.Runtime.Template = ""
	c := newFakeClient(t, app)
	cl := newSandboxClaimer(c)

	_, _, _, err := cl.EnsureClaim(context.Background(), app)
	if err == nil {
		t.Fatal("EnsureClaim with empty template should error")
	}
}

// TestBuildClaimSanitizesLabels: owner identities (emails, "provider|id"
// subjects) and over-long names are not valid label values; the claim must
// carry sanitized ones or the API server rejects it and the app never binds.
func TestBuildClaimSanitizesLabels(t *testing.T) {
	app := validApp(strings.Repeat("a", 70))
	app.Spec.Owner = "auth0|alice@example.com"
	u := newSandboxClaimer(nil).buildClaim(app, "node-24")

	labels := u.GetLabels()
	for k, v := range labels {
		if errs := validation.IsValidLabelValue(v); len(errs) > 0 {
			t.Errorf("label %s=%q is invalid: %v", k, v, errs)
		}
	}
	if got, want := labels[vibedv1.LabelOwner], "auth0_alice_example.com"; got != want {
		t.Errorf("owner label = %q, want %q", got, want)
	}
	if got, want := labels[appLabelKey], strings.Repeat("a", 63); got != want {
		t.Errorf("app label = %q, want %q", got, want)
	}

	// A name the deploy API accepts is used verbatim, so labels on existing
	// claims and the GC's join key are unchanged.
	ok := validApp("hello-world")
	if got := newSandboxClaimer(nil).buildClaim(ok, "node-24").GetLabels()[appLabelKey]; got != "hello-world" {
		t.Errorf("app label = %q, want hello-world", got)
	}
}

// TestEnsureClaimInvalidIsTerminal: a create the API server refuses as
// Invalid can never succeed on retry, so EnsureClaim reports it as
// ErrClaimRejected (Failed/ClaimRejected) instead of a retryable error.
func TestEnsureClaimInvalidIsTerminal(t *testing.T) {
	app := validApp("invalid-claim")
	c := fake.NewClientBuilder().
		WithScheme(newScheme(t)).
		WithObjects(app, sandboxTemplateObj("node-24", "default")).
		WithInterceptorFuncs(interceptor.Funcs{
			Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				return apierrors.NewInvalid(SandboxClaimGVK.GroupKind(), obj.GetName(), field.ErrorList{
					field.Invalid(field.NewPath("metadata", "labels"), "x|y", "invalid label value"),
				})
			},
		}).
		Build()

	_, _, _, err := newSandboxClaimer(c).EnsureClaim(context.Background(), app)
	if !errors.Is(err, ErrClaimRejected) {
		t.Fatalf("err = %v, want ErrClaimRejected", err)
	}
	if !strings.Contains(err.Error(), "invalid label value") {
		t.Errorf("err = %v, want the API server's reason in the message", err)
	}
}

// TestEnsureClaimTransientCreateErrorRetries: other create errors stay
// retryable.
func TestEnsureClaimTransientCreateErrorRetries(t *testing.T) {
	app := validApp("flaky-create")
	c := fake.NewClientBuilder().
		WithScheme(newScheme(t)).
		WithObjects(app, sandboxTemplateObj("node-24", "default")).
		WithInterceptorFuncs(interceptor.Funcs{
			Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
				return apierrors.NewServiceUnavailable("try later")
			},
		}).
		Build()

	_, _, _, err := newSandboxClaimer(c).EnsureClaim(context.Background(), app)
	if err == nil || errors.Is(err, ErrClaimRejected) {
		t.Fatalf("err = %v, want a retryable error", err)
	}
}
