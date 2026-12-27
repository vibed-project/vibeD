package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/vibed-project/vibeD/internal/authz"
	"github.com/vibed-project/vibeD/internal/config"
	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

func testConfig() config.JobsConfig {
	cfg := config.Default().Jobs
	cfg.Enabled = true
	cfg.AllowedImages = []string{"ghcr.io/vibed-project/"}
	cfg.MaxActivePerOwner = 2
	cfg.MaxActiveDeadline = time.Hour
	return cfg
}

func newService(t *testing.T, mut ...func(*config.JobsConfig)) *Service {
	t.Helper()
	cfg := testConfig()
	for _, m := range mut {
		m(&cfg)
	}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	sch := runtime.NewScheme()
	if err := vibedv1.AddToScheme(sch); err != nil {
		t.Fatal(err)
	}
	if err := corev1.AddToScheme(sch); err != nil {
		t.Fatal(err)
	}
	s.Client = fake.NewClientBuilder().WithScheme(sch).WithStatusSubresource(&vibedv1.VibedJob{}).
		WithInterceptorFuncs(interceptor.Funcs{Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			// The fake client sets no UID; a job's Secret is named after it.
			if _, ok := obj.(*vibedv1.VibedJob); ok {
				obj.SetUID(types.UID("uid-" + obj.GetName()))
			}
			return c.Create(ctx, obj, opts...)
		}}).Build()
	s.Namespace = "vibed-apps"
	return s
}

func drone(name string) CreateRequest {
	return CreateRequest{
		Name:   name,
		Image:  "ghcr.io/vibed-project/hived-drone@sha256:abc",
		Args:   []string{"run"},
		Env:    []vibedv1.EnvVar{{Name: "HIVED_RUN", Value: "r1"}},
		Labels: map[string]string{"hived.dev/run": "r1"},
	}
}

func TestCreateResolvesTheSpec(t *testing.T) {
	s := newService(t)
	job, created, err := s.Create(context.Background(), "alice", drone("cell-1"))
	if err != nil || !created {
		t.Fatalf("create: %v %v", created, err)
	}
	spec := job.Spec
	if spec.Owner != "alice" || spec.Resources.CPU != "500m" || spec.Resources.Memory != "256Mi" || spec.ActiveDeadline != "1h0m0s" {
		t.Fatalf("spec %+v", spec)
	}
	if job.Labels[vibedv1.LabelOwner] != "alice" || job.Labels["hived.dev/run"] != "r1" || job.Namespace != "vibed-apps" {
		t.Fatalf("meta %+v", job.ObjectMeta)
	}
}

func TestCreateIsIdempotentByName(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	if _, _, err := s.Create(ctx, "alice", drone("cell-1")); err != nil {
		t.Fatal(err)
	}
	job, created, err := s.Create(ctx, "alice", drone("cell-1"))
	if err != nil || created || job.Name != "cell-1" {
		t.Fatalf("same spec again: %v %v", created, err)
	}
	other := drone("cell-1")
	other.Args = []string{"other"}
	if _, _, err := s.Create(ctx, "alice", other); !errors.Is(err, ErrConflict) {
		t.Fatalf("different spec: %v", err)
	}
	relabeled := drone("cell-1")
	relabeled.Labels = map[string]string{"hived.dev/run": "r2"}
	if _, _, err := s.Create(ctx, "alice", relabeled); !errors.Is(err, ErrConflict) {
		t.Fatalf("different labels: %v", err)
	}
	if _, _, err := s.Create(ctx, "bob", drone("cell-1")); !errors.Is(err, ErrConflict) {
		t.Fatalf("another owner: %v", err)
	}
	// A stopped job with the same spec is still the same job.
	if _, err := s.Stop(ctx, "alice", "cell-1"); err != nil {
		t.Fatal(err)
	}
	if _, created, err := s.Create(ctx, "alice", drone("cell-1")); err != nil || created {
		t.Fatalf("after stop: %v %v", created, err)
	}
}

func TestCreateRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		mut func(*CreateRequest)
		cfg func(*config.JobsConfig)
	}{
		"bad name":          {mut: func(r *CreateRequest) { r.Name = "Cell_1" }},
		"image not allowed": {mut: func(r *CreateRequest) { r.Image = "docker.io/evil/x" }},
		"image prefix trick": {mut: func(r *CreateRequest) {
			r.Image = "ghcr.io/vibed-projectx/y"
		}},
		"no allowlist":         {cfg: func(c *config.JobsConfig) { c.AllowedImages = nil }},
		"digest required":      {mut: func(r *CreateRequest) { r.Image = "ghcr.io/vibed-project/x:latest" }, cfg: func(c *config.JobsConfig) { c.RequireDigest = true }},
		"env name":             {mut: func(r *CreateRequest) { r.Env = []vibedv1.EnvVar{{Name: "1A"}} }},
		"env twice":            {mut: func(r *CreateRequest) { r.Env = []vibedv1.EnvVar{{Name: "A"}, {Name: "A"}} }},
		"secret env name":      {mut: func(r *CreateRequest) { r.SecretEnv = []vibedv1.EnvVar{{Name: "a b", Value: "x"}} }},
		"secret env and env":   {mut: func(r *CreateRequest) { r.SecretEnv = []vibedv1.EnvVar{{Name: "HIVED_RUN", Value: "x"}} }},
		"secret env, no value": {mut: func(r *CreateRequest) { r.SecretEnv = []vibedv1.EnvVar{{Name: "TOKEN"}} }},
		"service not allowed":  {mut: func(r *CreateRequest) { r.Egress.AllowedServices = []string{"hived/other:80"} }},
		"service format": {
			mut: func(r *CreateRequest) { r.Egress.AllowedServices = []string{"hived-keeper"} },
			cfg: func(c *config.JobsConfig) { c.AllowedServices = []string{"hived/hived-keeper:8080"} },
		},
		"host with port":    {mut: func(r *CreateRequest) { r.Egress.AllowedHosts = []string{"api.example.com:443"} }},
		"host wildcard":     {mut: func(r *CreateRequest) { r.Egress.AllowedHosts = []string{"*"} }},
		"host inner star":   {mut: func(r *CreateRequest) { r.Egress.AllowedHosts = []string{"a.*.com"} }},
		"too much cpu":      {mut: func(r *CreateRequest) { r.Resources.CPU = "64" }},
		"bad memory":        {mut: func(r *CreateRequest) { r.Resources.Memory = "lots" }},
		"deadline over max": {mut: func(r *CreateRequest) { r.ActiveDeadline = "2h" }},
		"deadline garbage":  {mut: func(r *CreateRequest) { r.ActiveDeadline = "soon" }},
		"grace over max":    {mut: func(r *CreateRequest) { r.StopGracePeriod = "10m" }},
		"reserved label":    {mut: func(r *CreateRequest) { r.Labels = map[string]string{"vibed.dev/owner": "bob"} }},
		"bad label value":   {mut: func(r *CreateRequest) { r.Labels = map[string]string{"x": "a b"} }},
	} {
		t.Run(name, func(t *testing.T) {
			var cfgs []func(*config.JobsConfig)
			if tc.cfg != nil {
				cfgs = append(cfgs, tc.cfg)
			}
			s := newService(t, cfgs...)
			req := drone("cell-1")
			if tc.mut != nil {
				tc.mut(&req)
			}
			if _, _, err := s.Create(context.Background(), "alice", req); !errors.Is(err, ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestCreateCountsActiveJobs(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	for _, n := range []string{"a", "b"} {
		if _, _, err := s.Create(ctx, "alice", drone(n)); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := s.Create(ctx, "alice", drone("c")); !errors.Is(err, ErrQuota) {
		t.Fatalf("third active job: %v", err)
	}
	if _, _, err := s.Create(ctx, "bob", drone("d")); err != nil {
		t.Fatalf("another owner: %v", err)
	}
	// A finished job does not count.
	job := &vibedv1.VibedJob{}
	_ = s.Client.Get(ctx, types.NamespacedName{Namespace: "vibed-apps", Name: "a"}, job)
	job.Status.Phase = vibedv1.JobSucceeded
	if err := s.Client.Status().Update(ctx, job); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Create(ctx, "alice", drone("c")); err != nil {
		t.Fatalf("after one finished: %v", err)
	}
}

func TestOwnersSeeOnlyTheirJobs(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	_, _, _ = s.Create(ctx, "alice", drone("a"))
	if _, err := s.Get(ctx, "bob", "a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bob reads alice's job: %v", err)
	}
	if _, err := s.Stop(ctx, "bob", "a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bob stops alice's job: %v", err)
	}
	if err := s.Delete(ctx, "bob", "a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bob deletes alice's job: %v", err)
	}
	if items, total, _ := s.List(ctx, "bob", nil, 0, 0); total != 0 || len(items) != 0 {
		t.Fatalf("bob lists %d", total)
	}
}

func TestListFiltersByLabel(t *testing.T) {
	s := newService(t, func(c *config.JobsConfig) { c.MaxActivePerOwner = 10 })
	ctx := context.Background()
	for _, tc := range []struct{ name, run string }{{"c", "r1"}, {"a", "r1"}, {"b", "r2"}} {
		req := drone(tc.name)
		req.Labels = map[string]string{"hived.dev/run": tc.run, "hived.dev/hive": "h"}
		if _, _, err := s.Create(ctx, "alice", req); err != nil {
			t.Fatal(err)
		}
	}
	sel, _ := labels.Parse("hived.dev/run=r1")
	items, total, err := s.List(ctx, "alice", sel, 0, 0)
	if err != nil || total != 2 || items[0].Name != "a" || items[1].Name != "c" {
		t.Fatalf("list: %v %d %v", err, total, names(items))
	}
	items, total, _ = s.List(ctx, "alice", labels.Everything(), 1, 1)
	if total != 3 || len(items) != 1 || items[0].Name != "b" {
		t.Fatalf("page: %d %v", total, names(items))
	}
}

func names(items []vibedv1.VibedJob) string {
	var out []string
	for _, j := range items {
		out = append(out, j.Name)
	}
	return strings.Join(out, ",")
}

func TestStopAndDelete(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	_, _, _ = s.Create(ctx, "alice", drone("a"))
	job, err := s.Stop(ctx, "alice", "a")
	if err != nil || !job.Spec.Stop {
		t.Fatalf("stop: %v", err)
	}
	if _, err := s.Stop(ctx, "alice", "a"); err != nil {
		t.Fatalf("stop again: %v", err)
	}
	if err := s.Delete(ctx, "alice", "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, "alice", "a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
}

type denyAll struct{}

func (denyAll) Authorize(_ context.Context, req authz.Request) error {
	return &authz.DeniedError{Action: req.Action, Reason: "test"}
}

func TestAnAuthorizerDecides(t *testing.T) {
	s := newService(t)
	s.Authz = denyAll{}
	if _, _, err := s.Create(context.Background(), "alice", drone("a")); !authz.IsDenied(err) {
		t.Fatalf("create: %v", err)
	}
}

type recordAudit struct{ actions []string }

func (r *recordAudit) Record(_ context.Context, action, target, outcome, _ string) error {
	r.actions = append(r.actions, action+":"+target+":"+outcome)
	return nil
}

func TestMutationsAreAudited(t *testing.T) {
	s := newService(t)
	a := &recordAudit{}
	s.Audit = a
	ctx := context.Background()
	_, _, _ = s.Create(ctx, "alice", drone("a"))
	_, _ = s.Stop(ctx, "alice", "a")
	_ = s.Delete(ctx, "alice", "a")
	if got := strings.Join(a.actions, " "); got != "job.create:a:ok job.stop:a:ok job.delete:a:ok" {
		t.Fatalf("audit %s", got)
	}
}

func TestNewChecksTheConfig(t *testing.T) {
	for name, mut := range map[string]func(*config.JobsConfig){
		"quota":    func(c *config.JobsConfig) { c.MaxActivePerOwner = 0 },
		"logs":     func(c *config.JobsConfig) { c.MaxLogBytes = 0 },
		"max cpu":  func(c *config.JobsConfig) { c.MaxResources.CPU = "x" },
		"defaults": func(c *config.JobsConfig) { c.DefaultResources.Memory = "16Gi" },
	} {
		cfg := testConfig()
		mut(&cfg)
		if _, err := New(cfg); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

const tokenValue = "s3cr3t-token"

func withToken(value string) CreateRequest {
	r := drone("cell-1")
	r.SecretEnv = []vibedv1.EnvVar{{Name: "TOKEN", Value: value}}
	return r
}

func jobSecret(t *testing.T, s *Service) *corev1.Secret {
	t.Helper()
	got := &corev1.Secret{}
	if err := s.Client.Get(context.Background(), types.NamespacedName{Namespace: "vibed-apps", Name: "vjob-uid-cell-1"}, got); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestSecretEnvGoesIntoASecretOwnedByTheJob(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	job, _, err := s.Create(ctx, "alice", withToken(tokenValue))
	if err != nil {
		t.Fatal(err)
	}
	if len(job.Spec.SecretEnv) != 1 || job.Spec.SecretEnv[0] != "TOKEN" {
		t.Fatalf("spec.secretEnv %v", job.Spec.SecretEnv)
	}
	raw, err := json.Marshal(job)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), tokenValue) {
		t.Fatalf("the job holds the value: %s", raw)
	}
	sec := jobSecret(t, s)
	if string(sec.Data["TOKEN"]) != tokenValue || sec.Immutable == nil || !*sec.Immutable {
		t.Fatalf("secret %+v", sec)
	}
	if o := sec.OwnerReferences; len(o) != 1 || o[0].UID != job.UID || o[0].Kind != "VibedJob" {
		t.Fatalf("owner %+v", o)
	}

	// Again with another value: the same job, which keeps its first value.
	if _, created, err := s.Create(ctx, "alice", withToken("other")); err != nil || created {
		t.Fatalf("again: %v %v", created, err)
	}
	if string(jobSecret(t, s).Data["TOKEN"]) != tokenValue {
		t.Fatal("the value changed")
	}
	// Without the secret it is another job.
	if _, _, err := s.Create(ctx, "alice", drone("cell-1")); !errors.Is(err, ErrConflict) {
		t.Fatalf("without secret_env: %v", err)
	}
}

func TestCreatingAgainStoresASecretThatFailed(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	working := s.Client
	s.Client = interceptor.NewClient(working.(client.WithWatch), interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if _, ok := obj.(*corev1.Secret); ok {
				return apierrors.NewServiceUnavailable("down")
			}
			return c.Create(ctx, obj, opts...)
		},
	})
	_, _, err := s.Create(ctx, "alice", withToken(tokenValue))
	if err == nil || strings.Contains(err.Error(), tokenValue) {
		t.Fatalf("first create: %v", err)
	}
	s.Client = working
	if _, created, err := s.Create(ctx, "alice", withToken(tokenValue)); err != nil || created {
		t.Fatalf("again: %v %v", created, err)
	}
	if string(jobSecret(t, s).Data["TOKEN"]) != tokenValue {
		t.Fatal("no value")
	}
}

func TestCreateKeepsTheEgress(t *testing.T) {
	s := newService(t, func(c *config.JobsConfig) { c.AllowedServices = []string{"hived/hived-keeper:8080"} })
	req := drone("cell-1")
	req.Egress = vibedv1.JobEgress{AllowedHosts: []string{"API.example.com", "*.example.org"}, AllowedServices: []string{"hived/hived-keeper:8080"}}
	job, _, err := s.Create(context.Background(), "alice", req)
	if err != nil {
		t.Fatal(err)
	}
	e := job.Spec.Egress
	if strings.Join(e.AllowedHosts, ",") != "api.example.com,*.example.org" || strings.Join(e.AllowedServices, ",") != "hived/hived-keeper:8080" {
		t.Fatalf("egress %+v", e)
	}
	if _, created, err := s.Create(context.Background(), "alice", req); err != nil || created {
		t.Fatalf("again: %v %v", created, err)
	}
	if _, _, err := s.Create(context.Background(), "alice", drone("cell-1")); !errors.Is(err, ErrConflict) {
		t.Fatalf("other egress: %v", err)
	}
}

func TestNewChecksTheEgressConfig(t *testing.T) {
	for name, mut := range map[string]func(*config.JobsConfig){
		"service": func(c *config.JobsConfig) { c.AllowedServices = []string{"hived-keeper:8080"} },
		"port":    func(c *config.JobsConfig) { c.AllowedServices = []string{"hived/hived-keeper:70000"} },
		"posture": func(c *config.JobsConfig) { c.Egress = "closed" },
	} {
		cfg := testConfig()
		mut(&cfg)
		if _, err := New(cfg); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

// narrowJobs is a narrowing Authorizer (like the PDP).
type narrowJobs struct{ allow func(authz.Request) bool }

func (narrowJobs) Narrows() bool { return true }
func (n narrowJobs) Authorize(_ context.Context, r authz.Request) error {
	if n.allow(r) {
		return nil
	}
	return &authz.DeniedError{Action: r.Action, Reason: "narrowed"}
}

func TestANarrowingAuthorizerOnJobs(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	if _, _, err := s.Create(ctx, "alice", drone("a")); err != nil {
		t.Fatal(err)
	}
	// Allow-all can't widen: bob still doesn't see alice's job.
	s.Authz = narrowJobs{allow: func(authz.Request) bool { return true }}
	if _, err := s.Get(ctx, "bob", "a"); !errors.Is(err, ErrNotFound) {
		t.Errorf("bob reads alice's job: %v", err)
	}
	if _, err := s.Get(ctx, "alice", "a"); err != nil {
		t.Errorf("alice reads her job: %v", err)
	}
	// It can deny a create and a stop the owner check allows.
	s.Authz = narrowJobs{allow: func(r authz.Request) bool { return r.Action == authz.ActionJobGet }}
	if _, _, err := s.Create(ctx, "alice", drone("b")); !authz.IsDenied(err) {
		t.Errorf("create: %v, want denied", err)
	}
	if _, err := s.Stop(ctx, "alice", "a"); !authz.IsDenied(err) {
		t.Errorf("stop: %v, want denied", err)
	}
}
