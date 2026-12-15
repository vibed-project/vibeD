package egressauthz

import (
	"context"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

func TestK8sResolverAllowedFor(t *testing.T) {
	s := runtime.NewScheme()
	if err := vibedv1.AddToScheme(s); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	app := &vibedv1.VibedApp{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "vibed-apps"},
		Spec:       vibedv1.VibedAppSpec{Egress: vibedv1.Egress{AllowedHosts: []string{"api.example.com"}}},
		Status:     vibedv1.VibedAppStatus{PodIP: "10.0.0.5"},
	}
	c := fake.NewClientBuilder().
		WithScheme(s).
		WithIndex(&vibedv1.VibedApp{}, PodIPIndexField, IndexVibedAppPodIP).
		WithObjects(app).
		Build()
	r := &K8sResolver{Client: c, Namespace: "vibed-apps"}

	hosts, found := r.AllowedFor(context.Background(), "10.0.0.5")
	if !found || len(hosts) != 1 || hosts[0] != "api.example.com" {
		t.Fatalf("AllowedFor(bound IP) = %v, %v; want [api.example.com], true", hosts, found)
	}
	if _, found := r.AllowedFor(context.Background(), "10.9.9.9"); found {
		t.Error("unknown IP should not resolve to an app")
	}
	if _, found := r.AllowedFor(context.Background(), ""); found {
		t.Error("empty IP should not resolve")
	}

	// Pod IP change (sandbox rebind): the new IP resolves, the old one doesn't.
	app.Status.PodIP = "10.0.0.6"
	if err := c.Update(context.Background(), app); err != nil {
		t.Fatalf("update: %v", err)
	}
	hosts, found = r.AllowedFor(context.Background(), "10.0.0.6")
	if !found || len(hosts) != 1 || hosts[0] != "api.example.com" {
		t.Fatalf("AllowedFor(new IP) = %v, %v; want [api.example.com], true", hosts, found)
	}
	if _, found := r.AllowedFor(context.Background(), "10.0.0.5"); found {
		t.Error("stale IP should no longer resolve after the pod IP changes")
	}
}

func jobResolver(t *testing.T, jobs ...client.Object) *K8sResolver {
	t.Helper()
	s := runtime.NewScheme()
	if err := vibedv1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(s).
		WithIndex(&vibedv1.VibedApp{}, PodIPIndexField, IndexVibedAppPodIP).
		WithIndex(&vibedv1.VibedJob{}, JobPodIPIndexField, IndexVibedJobPodIP).
		WithObjects(jobs...).Build()
	return &K8sResolver{Client: c, Namespace: "vibed-apps", Jobs: true}
}

func egressJob(name, ns, ip string, phase vibedv1.JobPhase) *vibedv1.VibedJob {
	return &vibedv1.VibedJob{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec:       vibedv1.VibedJobSpec{Egress: vibedv1.JobEgress{AllowedHosts: []string{name + ".example.com"}}},
		Status:     vibedv1.VibedJobStatus{PodIP: ip, Phase: phase},
	}
}

func TestResolverFindsUnfinishedJobs(t *testing.T) {
	r := jobResolver(t,
		egressJob("running", "tenant-b", "10.0.0.5", vibedv1.JobRunning),
		egressJob("done", "vibed-apps", "10.0.0.6", vibedv1.JobSucceeded))
	ctx := context.Background()
	if hosts, ok := r.AllowedFor(ctx, "10.0.0.5"); !ok || len(hosts) != 1 || hosts[0] != "running.example.com" {
		t.Fatalf("running job: %v %v", hosts, ok)
	}
	if _, ok := r.AllowedFor(ctx, "10.0.0.6"); ok {
		t.Fatal("a finished job's IP may belong to another Pod")
	}
	if _, ok := r.AllowedFor(ctx, jobStarting); ok {
		t.Fatal("the starting marker resolved as an IP")
	}
	r.Jobs = false
	if _, ok := r.AllowedFor(ctx, "10.0.0.5"); ok {
		t.Fatal("jobs are off")
	}
}

func TestResolverWaitsForAStartingJob(t *testing.T) {
	job := egressJob("new", "vibed-apps", "", vibedv1.JobPending)
	r := jobResolver(t, job)
	r.JobWait = 10 * time.Second
	ctx := context.Background()

	go func() {
		time.Sleep(200 * time.Millisecond)
		job.Status.PodIP = "10.0.0.7"
		_ = r.Client.Update(ctx, job)
	}()
	if _, ok := r.AllowedFor(ctx, "10.0.0.7"); !ok {
		t.Fatal("the job's first connection was denied")
	}

	// No job is starting now, so an unknown IP is answered at once.
	begin := time.Now()
	if _, ok := r.AllowedFor(ctx, "10.9.9.9"); ok || time.Since(begin) > 5*time.Second {
		t.Fatalf("unknown IP: %v after %s", ok, time.Since(begin))
	}
}

func TestSystemHostsDoNotWaitForJobs(t *testing.T) {
	r := jobResolver(t, egressJob("new", "vibed-apps", "", vibedv1.JobPending))
	r.JobWait = time.Minute
	d := &Decider{Resolver: r, SystemHosts: []string{"10.1.1.1"}, SafePorts: map[int]bool{80: true}}
	begin := time.Now()
	if dec := d.Decide(context.Background(), "10.9.9.9", "10.1.1.1:80", false); !dec.Allow || time.Since(begin) > 10*time.Second {
		t.Fatalf("%+v after %s", dec, time.Since(begin))
	}
}
