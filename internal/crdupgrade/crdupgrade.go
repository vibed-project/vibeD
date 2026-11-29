// Package crdupgrade brings vibeD's installed CustomResourceDefinitions up to
// the schema this binary was built with.
//
// Helm installs CRDs from a chart's crds/ directory on first install and never
// touches them again, so a release that adds a field to a CRD silently loses
// that field on upgraded clusters (the API server prunes unknown fields). The
// controller fixes that at startup by replacing the spec of each vibeD CRD
// that already exists with the embedded one.
//
// It deliberately never creates a CRD: creation stays with the installer, and
// the controller's RBAC can be limited to get/update on the named CRDs.
package crdupgrade

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"path"
	"sort"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"
)

// CRDGVK is apiextensions.k8s.io/v1 CustomResourceDefinition.
var CRDGVK = schema.GroupVersionKind{Group: "apiextensions.k8s.io", Version: "v1", Kind: "CustomResourceDefinition"}

// Result is what Upgrade did with one CRD.
type Result string

const (
	Updated   Result = "updated"   // spec replaced with the embedded one
	Unchanged Result = "unchanged" // already identical
	Missing   Result = "missing"   // not installed; left for the installer
	Forbidden Result = "forbidden" // RBAC does not allow it; left alone
)

// Load parses every *.yaml in fsys as a CRD manifest, sorted by name.
func Load(fsys fs.FS) ([]*unstructured.Unstructured, error) {
	names, err := fs.Glob(fsys, "*.yaml")
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	var out []*unstructured.Unstructured
	for _, n := range names {
		raw, err := fs.ReadFile(fsys, n)
		if err != nil {
			return nil, err
		}
		u := &unstructured.Unstructured{}
		if err := yaml.Unmarshal(raw, &u.Object); err != nil {
			return nil, fmt.Errorf("%s: %w", n, err)
		}
		if u.GroupVersionKind() != CRDGVK || u.GetName() == "" {
			return nil, fmt.Errorf("%s: not a named %s", path.Base(n), CRDGVK.Kind)
		}
		if _, ok := u.Object["spec"].(map[string]any); !ok {
			return nil, fmt.Errorf("%s: no spec", n)
		}
		out = append(out, u)
	}
	return out, nil
}

// Upgrade replaces the spec of each installed CRD in want with the embedded
// spec. Per-CRD outcomes are returned; an error is returned only for failures
// other than Missing and Forbidden, after every CRD has been tried.
func Upgrade(ctx context.Context, c client.Client, want []*unstructured.Unstructured, logger *slog.Logger) (map[string]Result, error) {
	results := make(map[string]Result, len(want))
	var firstErr error
	for _, w := range want {
		r, err := upgradeOne(ctx, c, w)
		name := w.GetName()
		if err != nil {
			logger.Error("CRD upgrade failed", "crd", name, "error", err)
			if firstErr == nil {
				firstErr = fmt.Errorf("upgrade CRD %s: %w", name, err)
			}
			continue
		}
		results[name] = r
		switch r {
		case Updated:
			logger.Info("CRD upgraded to this controller's schema", "crd", name)
		case Missing:
			logger.Warn("CRD not installed; install it with the chart or crds/", "crd", name)
		case Forbidden:
			logger.Warn("not allowed to update CRD; re-apply it by hand after upgrades", "crd", name)
		}
	}
	return results, firstErr
}

func upgradeOne(ctx context.Context, c client.Client, want *unstructured.Unstructured) (Result, error) {
	live := &unstructured.Unstructured{}
	live.SetGroupVersionKind(CRDGVK)
	if err := c.Get(ctx, client.ObjectKey{Name: want.GetName()}, live); err != nil {
		switch {
		case apierrors.IsNotFound(err):
			return Missing, nil
		case apierrors.IsForbidden(err):
			return Forbidden, nil
		}
		return "", err
	}

	live.Object["spec"] = want.Object["spec"]
	anns := live.GetAnnotations()
	if anns == nil {
		anns = map[string]string{}
	}
	annsChanged := false
	for k, v := range want.GetAnnotations() {
		if anns[k] != v {
			anns[k], annsChanged = v, true
		}
	}
	live.SetAnnotations(anns)

	// The API server defaults parts of a CRD spec, so comparing the live spec
	// with the manifest would always differ. A dry run answers the real
	// question: generation only moves when the spec changes.
	gen := live.GetGeneration()
	probe := live.DeepCopy()
	if err := c.Update(ctx, probe, client.DryRunAll); err != nil {
		if apierrors.IsForbidden(err) {
			return Forbidden, nil
		}
		return "", err
	}
	if probe.GetGeneration() == gen && !annsChanged {
		return Unchanged, nil
	}
	// Update carries live's resourceVersion: a concurrent writer (another
	// replica starting) makes this a conflict, which the next start retries.
	if err := c.Update(ctx, live); err != nil {
		if apierrors.IsForbidden(err) {
			return Forbidden, nil
		}
		return "", err
	}
	return Updated, nil
}
