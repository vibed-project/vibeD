package egressauthz

import (
	"context"
	"strings"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// Resolver maps a source pod IP to the egress allow-list of the VibedApp whose
// bound sandbox has that IP. found=false means the IP isn't a known sandbox
// (then only system hosts are allowed).
type Resolver interface {
	AllowedFor(ctx context.Context, srcIP string) (hosts []string, found bool)
}

// Policy is what the gateway needs to know about the app behind a source IP.
type Policy struct {
	AllowedHosts []string
	// InspectHosts are hosts this app declared egress credentials for: its
	// HTTPS connections to them are TLS-terminated by the gateway.
	InspectHosts []string
	// App ("namespace/name", of the app or job) and Credentials feed the credential injector.
	App         string
	Credentials []vibedv1.EgressCredential
}

// PolicyResolver is the richer form of Resolver the Envoy path uses.
// Resolvers that don't implement it never inspect.
type PolicyResolver interface {
	PolicyFor(ctx context.Context, srcIP string) (Policy, bool)
}

// InspectHostsOf returns the normalized, de-duplicated credential hosts of
// app. A credential host that isn't also allow-listed is ignored: declaring a
// credential never widens what the app may reach.
func InspectHostsOf(app *vibedv1.VibedApp) []string {
	var out []string
	seen := map[string]bool{}
	for _, c := range app.Spec.Egress.Credentials {
		h := normalizeHost(c.Host)
		if h == "" || seen[h] || strings.HasPrefix(h, "*") || !Match(app.Spec.Egress.AllowedHosts, h) {
			continue
		}
		seen[h] = true
		out = append(out, h)
	}
	return out
}

// PodIPIndexField is the cache index mapping a VibedApp to its bound sandbox
// pod IP (status.podIP). The egress binary registers it on its manager (and
// tests on the fake client) via IndexVibedAppPodIP so AllowedFor is an indexed
// map hit instead of a full-list scan.
const PodIPIndexField = "status.podIP"

// IndexVibedAppPodIP is the PodIPIndexField extractor. Apps without a bound
// pod IP are not indexed.
func IndexVibedAppPodIP(obj client.Object) []string {
	app, ok := obj.(*vibedv1.VibedApp)
	if !ok || app.Status.PodIP == "" {
		return nil
	}
	return []string{app.Status.PodIP}
}

// JobPodIPIndexField is the cache index mapping an unfinished VibedJob to its
// Pod IP, or to jobStarting while it has none (IndexVibedJobPodIP). A finished
// job is not indexed: its IP may belong to another Pod by then.
const JobPodIPIndexField = "job.status.podIP"

const jobStarting = "starting"

// IndexVibedJobPodIP is the JobPodIPIndexField extractor.
func IndexVibedJobPodIP(obj client.Object) []string {
	job, ok := obj.(*vibedv1.VibedJob)
	if !ok || job.Status.Finished() {
		return nil
	}
	if job.Status.PodIP == "" {
		return []string{jobStarting}
	}
	return []string{job.Status.PodIP}
}

// K8sResolver resolves via the VibedApp list — status.podIP records the bound
// sandbox pod's IP. Backed by a cached client (controller-runtime manager), so
// the List is served from a watched local cache, not a live API call per
// request. The client MUST have PodIPIndexField registered.
type K8sResolver struct {
	Client    client.Client
	Namespace string
	// Jobs also resolves VibedJobs, in any namespace. The client MUST then have
	// JobPodIPIndexField registered.
	Jobs bool
	// JobWait is how long to wait for an unknown IP while some job is starting.
	// A job's container can connect before its Pod's IP reaches its status.
	JobWait time.Duration
}

// jobStarting reports whether some unfinished job has no Pod IP yet.
func (r *K8sResolver) jobStarting(ctx context.Context) bool {
	var list vibedv1.VibedJobList
	err := r.Client.List(ctx, &list, client.MatchingFields{JobPodIPIndexField: jobStarting}, client.Limit(1))
	return err == nil && len(list.Items) > 0
}

type noJobWait struct{}

// withoutJobWait makes a lookup answer at once, for a destination that is
// allowed whoever asks.
func withoutJobWait(ctx context.Context) context.Context {
	return context.WithValue(ctx, noJobWait{}, true)
}

// jobPolicy finds the unfinished job whose Pod has srcIP.
func (r *K8sResolver) jobPolicy(ctx context.Context, srcIP string) (Policy, bool) {
	if !r.Jobs {
		return Policy{}, false
	}
	wait := r.JobWait
	if ctx.Value(noJobWait{}) != nil {
		wait = 0
	}
	deadline := time.Now().Add(wait)
	for {
		// Asked before the IP: a job that gets its IP in between is then found,
		// instead of being neither starting nor there.
		starting := time.Now().Before(deadline) && r.jobStarting(ctx)
		var list vibedv1.VibedJobList
		if err := r.Client.List(ctx, &list, client.MatchingFields{JobPodIPIndexField: srcIP}); err != nil {
			return Policy{}, false
		}
		if len(list.Items) > 0 {
			job := &list.Items[0]
			return Policy{AllowedHosts: job.Spec.Egress.AllowedHosts, App: job.Namespace + "/" + job.Name}, true
		}
		if !starting {
			return Policy{}, false
		}
		select {
		case <-ctx.Done():
			return Policy{}, false
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (r *K8sResolver) AllowedFor(ctx context.Context, srcIP string) ([]string, bool) {
	p, ok := r.PolicyFor(ctx, srcIP)
	return p.AllowedHosts, ok
}

// PolicyFor implements PolicyResolver.
func (r *K8sResolver) PolicyFor(ctx context.Context, srcIP string) (Policy, bool) {
	if srcIP == "" {
		return Policy{}, false
	}
	var list vibedv1.VibedAppList
	if err := r.Client.List(ctx, &list, client.InNamespace(r.Namespace), client.MatchingFields{PodIPIndexField: srcIP}); err != nil {
		return Policy{}, false
	}
	if len(list.Items) == 0 {
		return r.jobPolicy(ctx, srcIP)
	}
	// As before, the first listed match wins (an IP bound to two apps is a
	// transient state at most).
	app := &list.Items[0]
	return Policy{
		AllowedHosts: app.Spec.Egress.AllowedHosts,
		InspectHosts: InspectHostsOf(app),
		App:          app.Namespace + "/" + app.Name,
		Credentials:  app.Spec.Egress.Credentials,
	}, true
}
