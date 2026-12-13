package controller

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// fakeSources stands in for the s3 tarball resolver: every call mints a new
// "pre-signed" URL, so a test can tell a freshly resolved URL from a stored one.
type fakeSources struct {
	mu    sync.Mutex
	calls []string
	err   error
}

func (f *fakeSources) FetchURL(_ context.Context, ref string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, ref)
	if f.err != nil {
		return "", f.err
	}
	key := ref[strings.LastIndex(ref, "/")+1:]
	if i := strings.IndexByte(key, '?'); i >= 0 {
		key = key[:i]
	}
	return fmt.Sprintf("https://minio.test/bucket/%s?X-Amz-Signature=sig%d", key, len(f.calls)), nil
}

func (f *fakeSources) got() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// The injector must receive a freshly resolved fetch URL on every inject,
// while the stored spec keeps the durable reference. Before the fix the
// stored (pre-signed, expiring) URL was sent as-is.
func TestInjectResolvesSourceEachTime(t *testing.T) {
	app := genApp(validApp("resolve"))
	inj := &recordingInjector{}
	src := &fakeSources{}
	r := newReconciler(t, app, func(r *Reconciler) {
		r.Injector = inj
		r.Sources = src
	})

	got := reconcileUntil(t, r, app, "Ready at v1", func(a *vibedv1.VibedApp) bool {
		return a.Status.Phase == vibedv1.PhaseReady
	})
	if got.Spec.Source.TarballRef != "s3://bucket/resolve.tar.gz" {
		t.Fatalf("stored tarballRef = %q, want the durable reference", got.Spec.Source.TarballRef)
	}

	// A rollback (or any spec change) long after the upload re-injects: the
	// agent gets a new URL, not the one minted for the first inject.
	updateSpec(t, r, app, func(a *vibedv1.VibedApp) {
		a.Spec.Source.TarballRef = "s3://bucket/resolve.v2.tar.gz"
	})
	reconcileUntil(t, r, app, "Ready at v2", func(a *vibedv1.VibedApp) bool {
		return a.Status.Phase == vibedv1.PhaseReady && a.Status.ObservedGeneration == a.Generation
	})

	injected := inj.got()
	want := []string{
		"https://minio.test/bucket/resolve.tar.gz?X-Amz-Signature=sig1",
		"https://minio.test/bucket/resolve.v2.tar.gz?X-Amz-Signature=sig2",
	}
	if len(injected) != len(want) || injected[0] != want[0] || injected[1] != want[1] {
		t.Fatalf("injected %v, want %v", injected, want)
	}
	if calls := src.got(); len(calls) != 2 || calls[0] != "s3://bucket/resolve.tar.gz" || calls[1] != "s3://bucket/resolve.v2.tar.gz" {
		t.Fatalf("resolver calls = %v, want the stored references", calls)
	}
}

// An app deployed before references were durable stores an expired
// pre-signed URL; it is handed to the resolver (which re-signs it) rather
// than sent to the agent as-is.
func TestInjectResolvesLegacyPresignedRef(t *testing.T) {
	const legacy = "https://minio.test/bucket/old.v1.abc.tar.gz?X-Amz-Signature=expired&X-Amz-Expires=900"
	app := genApp(validApp("legacy"))
	app.Spec.Source.TarballRef = legacy
	inj := &recordingInjector{}
	src := &fakeSources{}
	r := newReconciler(t, app, func(r *Reconciler) {
		r.Injector = inj
		r.Sources = src
	})

	reconcileUntil(t, r, app, "Ready", func(a *vibedv1.VibedApp) bool {
		return a.Status.Phase == vibedv1.PhaseReady
	})
	if calls := src.got(); len(calls) != 1 || calls[0] != legacy {
		t.Fatalf("resolver calls = %v, want [%s]", calls, legacy)
	}
	if got := inj.got(); len(got) != 1 || got[0] != "https://minio.test/bucket/old.v1.abc.tar.gz?X-Amz-Signature=sig1" {
		t.Fatalf("injected %v, want the re-signed URL", got)
	}
}

// A reference that cannot be resolved never reaches the agent.
func TestInjectResolveErrorDoesNotInject(t *testing.T) {
	app := genApp(validApp("unresolvable"))
	inj := &recordingInjector{}
	src := &fakeSources{err: errors.New("no s3 config")}
	r := newReconciler(t, app, func(r *Reconciler) {
		r.Injector = inj
		r.Sources = src
	})

	var got *vibedv1.VibedApp
	for i := 0; i < 8; i++ {
		got, _ = runOnce(t, r, app)
	}
	if got.Status.Phase == vibedv1.PhaseReady {
		t.Fatal("app became Ready although its source could not be resolved")
	}
	if n := len(inj.got()); n != 0 {
		t.Fatalf("injected %d times with an unresolved source", n)
	}
	if len(src.got()) == 0 {
		t.Fatal("resolver was never consulted")
	}
}

// recordingFastLane records the tarball ref of every deploy.
type recordingFastLane struct{ refs []string }

func (f *recordingFastLane) Deploy(_ context.Context, app *vibedv1.VibedApp) (string, error) {
	f.refs = append(f.refs, app.Spec.Source.TarballRef)
	return "vibed-workerd-0.vibed-workerd.vibed-system.svc:9137", nil
}

func (f *recordingFastLane) Remove(context.Context, *vibedv1.VibedApp) error { return nil }

func TestFastLaneDeployResolvesSource(t *testing.T) {
	app := workerdApp("fast-resolve")
	fl := &recordingFastLane{}
	src := &fakeSources{}
	r := newReconciler(t, app, func(r *Reconciler) {
		r.FastLane = fl
		r.Sources = src
	})

	got, _ := runOnce(t, r, app)
	if got.Status.Phase != vibedv1.PhaseReady {
		t.Fatalf("phase = %q, want Ready", got.Status.Phase)
	}
	if len(fl.refs) != 1 || fl.refs[0] != "https://minio.test/bucket/fast-resolve.tar.gz?X-Amz-Signature=sig1" {
		t.Fatalf("fast lane got %v, want a freshly resolved URL", fl.refs)
	}
	if got.Spec.Source.TarballRef != "s3://bucket/fast-resolve.tar.gz" {
		t.Fatalf("stored tarballRef = %q, want the durable reference", got.Spec.Source.TarballRef)
	}
}

func TestFastLaneResolveErrorDoesNotDeploy(t *testing.T) {
	app := workerdApp("fast-unresolvable")
	fl := &recordingFastLane{}
	r := newReconciler(t, app, func(r *Reconciler) {
		r.FastLane = fl
		r.Sources = &fakeSources{err: errors.New("no s3 config")}
	})

	got, res := runOnce(t, r, app)
	if got.Status.Phase == vibedv1.PhaseReady || len(fl.refs) != 0 {
		t.Fatalf("phase=%q deploys=%v: an unresolved source must not be deployed", got.Status.Phase, fl.refs)
	}
	if res.RequeueAfter == 0 {
		t.Error("expected a requeue")
	}
}
