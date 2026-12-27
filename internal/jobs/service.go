// Package jobs is the service behind /v1/jobs: it creates VibedJobs, reads
// them back, stops and deletes them, and streams their logs
// (docs/docs/adr/ADR-0002-run-to-completion-jobs.md). vibed-controller runs
// each job as one Pod.
package jobs

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/vibed-project/vibeD/internal/audit"
	vibedauth "github.com/vibed-project/vibeD/internal/auth"
	"github.com/vibed-project/vibeD/internal/authz"
	"github.com/vibed-project/vibeD/internal/config"
	"github.com/vibed-project/vibeD/internal/tenant"
	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

var (
	// ErrNotFound: no such job, or not one the caller may see.
	ErrNotFound = errors.New("job not found")
	// ErrConflict: a job of that name exists with a different spec.
	ErrConflict = errors.New("a job of that name exists with a different spec")
	// ErrInvalid wraps every validation failure of a create request.
	ErrInvalid = errors.New("invalid job")
	// ErrQuota: the owner has too many jobs that have not finished.
	ErrQuota = errors.New("too many active jobs")
	// ErrNoPod: the job has no Pod yet, so it has no logs.
	ErrNoPod = errors.New("the job has no Pod yet")
)

var (
	dnsLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	// hostPattern is an exact hostname or "*." and a domain.
	hostPattern = regexp.MustCompile(`^(\*\.)?([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)*[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	envName     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,254}$`)
)

// Auditor records a mutating action, as deploy.Auditor does.
type Auditor interface {
	Record(ctx context.Context, action, target, outcome, detail string) error
}

// Service creates and reads VibedJobs. Safe for concurrent use.
type Service struct {
	Client client.Client
	// Clientset reads Pod logs. nil disables Logs.
	Clientset kubernetes.Interface
	// Namespace is the single-tenant default namespace.
	Namespace string
	Tenants   tenant.Resolver
	Authz     authz.Authorizer
	Audit     Auditor

	cfg       config.JobsConfig
	defaults  vibedv1.JobResources
	maxCPU    resource.Quantity
	maxMemory resource.Quantity
}

// New checks cfg and returns a Service for it. The caller fills in the
// clients and seams.
func New(cfg config.JobsConfig) (*Service, error) {
	s := &Service{cfg: cfg}
	if cfg.MaxActivePerOwner <= 0 {
		return nil, fmt.Errorf("jobs.maxActivePerOwner must be positive")
	}
	if cfg.MaxLogBytes <= 0 {
		return nil, fmt.Errorf("jobs.maxLogBytes must be positive")
	}
	var err error
	if s.maxCPU, err = resource.ParseQuantity(cfg.MaxResources.CPU); err != nil {
		return nil, fmt.Errorf("jobs.maxResources.cpu: %w", err)
	}
	if s.maxMemory, err = resource.ParseQuantity(cfg.MaxResources.Memory); err != nil {
		return nil, fmt.Errorf("jobs.maxResources.memory: %w", err)
	}
	for _, ref := range cfg.AllowedServices {
		if _, err := vibedv1.ParseJobServiceRef(ref); err != nil {
			return nil, fmt.Errorf("jobs.allowedServices: %w", err)
		}
	}
	switch cfg.Egress {
	case "", config.JobEgressAllowlist, config.JobEgressPublic, config.JobEgressOpen:
	default:
		return nil, fmt.Errorf("jobs.egress %q: want allowlist, public or open", cfg.Egress)
	}
	s.defaults = vibedv1.JobResources{CPU: cfg.DefaultResources.CPU, Memory: cfg.DefaultResources.Memory}
	if err := s.checkResources(&s.defaults); err != nil {
		return nil, fmt.Errorf("jobs.defaultResources: %w", err)
	}
	return s, nil
}

// Config returns the configuration the Service was built with.
func (s *Service) Config() config.JobsConfig { return s.cfg }

// CreateRequest is one job to create.
type CreateRequest struct {
	Name    string
	Image   string
	Command []string
	Args    []string
	Env     []vibedv1.EnvVar
	// SecretEnv are environment variables whose values go into a Secret owned
	// by the job. They never reach the job's spec, an error or the audit log.
	SecretEnv       []vibedv1.EnvVar
	Egress          vibedv1.JobEgress
	Labels          map[string]string
	Resources       vibedv1.JobResources
	ActiveDeadline  string
	StopGracePeriod string
}

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// spec validates req and resolves it into the spec the job will have.
func (s *Service) spec(owner string, req CreateRequest) (vibedv1.VibedJobSpec, error) {
	if !dnsLabel.MatchString(req.Name) {
		return vibedv1.VibedJobSpec{}, invalid("name %q: want a DNS label of at most 63 characters", req.Name)
	}
	if err := s.checkImage(req.Image); err != nil {
		return vibedv1.VibedJobSpec{}, err
	}
	if len(req.Command) > 64 || len(req.Args) > 256 || len(req.Env)+len(req.SecretEnv) > 128 {
		return vibedv1.VibedJobSpec{}, invalid("too many command, args or env entries")
	}
	seen := map[string]bool{}
	for _, e := range req.Env {
		if !envName.MatchString(e.Name) {
			return vibedv1.VibedJobSpec{}, invalid("env name %q", e.Name)
		}
		if seen[e.Name] {
			return vibedv1.VibedJobSpec{}, invalid("env %q is set twice", e.Name)
		}
		seen[e.Name] = true
	}
	var secretEnv []string
	for _, e := range req.SecretEnv {
		if !envName.MatchString(e.Name) {
			return vibedv1.VibedJobSpec{}, invalid("secret_env name %q", e.Name)
		}
		if seen[e.Name] {
			return vibedv1.VibedJobSpec{}, invalid("env %q is set twice", e.Name)
		}
		if e.Value == "" {
			return vibedv1.VibedJobSpec{}, invalid("secret_env %q has no value", e.Name)
		}
		seen[e.Name] = true
		secretEnv = append(secretEnv, e.Name)
	}
	egress, err := s.checkEgress(req.Egress)
	if err != nil {
		return vibedv1.VibedJobSpec{}, err
	}
	res := req.Resources
	if res.CPU == "" {
		res.CPU = s.defaults.CPU
	}
	if res.Memory == "" {
		res.Memory = s.defaults.Memory
	}
	if err := s.checkResources(&res); err != nil {
		return vibedv1.VibedJobSpec{}, invalid("%v", err)
	}
	deadline := req.ActiveDeadline
	if deadline != "" {
		d, err := time.ParseDuration(deadline)
		if err != nil || d < time.Second {
			return vibedv1.VibedJobSpec{}, invalid("activeDeadline %q: want a duration of at least 1s", deadline)
		}
		if s.cfg.MaxActiveDeadline > 0 && d > s.cfg.MaxActiveDeadline {
			return vibedv1.VibedJobSpec{}, invalid("activeDeadline %s is over the maximum %s", d, s.cfg.MaxActiveDeadline)
		}
	} else if s.cfg.MaxActiveDeadline > 0 {
		deadline = s.cfg.MaxActiveDeadline.String()
	}
	if g := req.StopGracePeriod; g != "" {
		d, err := time.ParseDuration(g)
		if err != nil || d < 0 || d > vibedv1.MaxJobStopGrace {
			return vibedv1.VibedJobSpec{}, invalid("stopGracePeriod %q: want a duration from 0s to %s", g, vibedv1.MaxJobStopGrace)
		}
	}
	return vibedv1.VibedJobSpec{
		Owner:           owner,
		Image:           req.Image,
		Command:         req.Command,
		Args:            req.Args,
		Env:             req.Env,
		SecretEnv:       secretEnv,
		Egress:          egress,
		Resources:       res,
		ActiveDeadline:  deadline,
		StopGracePeriod: req.StopGracePeriod,
	}, nil
}

// checkEgress validates in, and returns it with lower-case hosts.
func (s *Service) checkEgress(in vibedv1.JobEgress) (vibedv1.JobEgress, error) {
	if len(in.AllowedHosts) > 64 || len(in.AllowedServices) > 16 {
		return vibedv1.JobEgress{}, invalid("at most 64 allowed_hosts and 16 allowed_services")
	}
	var out vibedv1.JobEgress
	for _, h := range in.AllowedHosts {
		h = strings.ToLower(h)
		if len(h) > 253 || !hostPattern.MatchString(h) {
			return vibedv1.JobEgress{}, invalid("allowed_hosts %q: want a hostname without a port, or *.domain", h)
		}
		out.AllowedHosts = append(out.AllowedHosts, h)
	}
	for _, ref := range in.AllowedServices {
		if _, err := vibedv1.ParseJobServiceRef(ref); err != nil {
			return vibedv1.JobEgress{}, invalid("allowed_services: %v", err)
		}
		if !slices.Contains(s.cfg.AllowedServices, ref) {
			return vibedv1.JobEgress{}, invalid("service %q is not allowed by the operator (jobs.allowedServices)", ref)
		}
		out.AllowedServices = append(out.AllowedServices, ref)
	}
	return out, nil
}

func (s *Service) checkImage(image string) error {
	if image == "" || len(image) > 512 || strings.ContainsAny(image, " \t\r\n") {
		return invalid("image is empty or malformed")
	}
	if s.cfg.RequireDigest && !strings.Contains(image, "@sha256:") {
		return invalid("image %q: the operator requires a reference pinned by @sha256: digest", image)
	}
	for _, p := range s.cfg.AllowedImages {
		if p != "" && strings.HasPrefix(image, p) {
			return nil
		}
	}
	return invalid("image %q is not allowed by the operator (jobs.allowedImages)", image)
}

func (s *Service) checkResources(r *vibedv1.JobResources) error {
	c, err := resource.ParseQuantity(r.CPU)
	if err != nil || c.Sign() <= 0 {
		return fmt.Errorf("resources.cpu %q: want a positive quantity", r.CPU)
	}
	m, err := resource.ParseQuantity(r.Memory)
	if err != nil || m.Sign() <= 0 {
		return fmt.Errorf("resources.memory %q: want a positive quantity", r.Memory)
	}
	if !s.maxCPU.IsZero() && c.Cmp(s.maxCPU) > 0 {
		return fmt.Errorf("resources.cpu %s is over the maximum %s", c.String(), s.maxCPU.String())
	}
	if !s.maxMemory.IsZero() && m.Cmp(s.maxMemory) > 0 {
		return fmt.Errorf("resources.memory %s is over the maximum %s", m.String(), s.maxMemory.String())
	}
	return nil
}

// checkLabels validates client labels: valid Kubernetes labels, at most 32,
// none under a prefix vibeD or Kubernetes reserves.
func checkLabels(in map[string]string) error {
	if len(in) > 32 {
		return invalid("at most 32 labels")
	}
	for k, v := range in {
		if vibedv1.ReservedLabel(k) {
			return invalid("label %q uses a reserved prefix", k)
		}
		if msgs := validation.IsQualifiedName(k); len(msgs) > 0 {
			return invalid("label %q: %s", k, strings.Join(msgs, "; "))
		}
		if msgs := validation.IsValidLabelValue(v); len(msgs) > 0 {
			return invalid("label %q value: %s", k, strings.Join(msgs, "; "))
		}
	}
	return nil
}

// Create creates the job, or returns the existing one when a job of that name
// exists with the same spec and labels (created is then false). A job of
// that name with anything different is ErrConflict.
//
// The values of SecretEnv are not compared, because they cannot be read back:
// an existing job keeps the values it was created with.
func (s *Service) Create(ctx context.Context, owner string, req CreateRequest) (job *vibedv1.VibedJob, created bool, err error) {
	t, err := s.tenant(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("resolve tenant: %w", err)
	}
	ctx = audit.WithFields(ctx, audit.Fields{TenantID: t.ID})
	spec, err := s.spec(owner, req)
	if err != nil {
		return nil, false, err
	}
	if err := checkLabels(req.Labels); err != nil {
		return nil, false, err
	}
	hive, isHive := vibedauth.HivePrincipalFromContext(ctx)
	if isHive && hive.Use != vibedauth.HivedUseRun {
		err := &authz.DeniedError{Action: authz.ActionJobCreate, Reason: "only a hiveD run token can create a job"}
		_ = s.record(ctx, "job.create", req.Name, "denied", err.Error())
		return nil, false, err
	}
	if err := s.authorize(ctx, authz.ActionJobCreate, nil, owner); err != nil {
		_ = s.record(ctx, "job.create", req.Name, "denied", err.Error())
		return nil, false, err
	}
	lbls := map[string]string{}
	for k, v := range req.Labels {
		lbls[k] = v
	}
	detail := spec.Image
	if isHive {
		lbls[vibedv1.LabelHivedHive] = hive.Hive
		lbls[vibedv1.LabelHivedColony] = hive.Colony
		lbls[vibedv1.LabelHivedRun] = hive.Run
		lbls[vibedv1.LabelHivedAttempt] = strconv.Itoa(int(hive.Attempt))
		detail = fmt.Sprintf("%s colony=%s run=%s attempt=%d", spec.Image, hive.Colony, hive.Run, hive.Attempt)
		if hive.OnBehalfOf != "" {
			// The person the Run acts for, as (iss, sub), so the record can be
			// joined with the other projects' (ADR-0003).
			detail += fmt.Sprintf(" on_behalf_of_iss=%q on_behalf_of=%q", hive.OnBehalfOfIss, hive.OnBehalfOf)
		}
	}
	lbls[vibedv1.LabelOwner] = vibedv1.SanitizeLabel(owner)
	if t.ID != "" {
		lbls[vibedv1.LabelTenant] = vibedv1.SanitizeLabel(t.ID)
	}
	want := &vibedv1.VibedJob{
		ObjectMeta: metav1.ObjectMeta{Name: req.Name, Namespace: t.Namespace, Labels: lbls},
		Spec:       spec,
	}
	if existing, err := s.existing(ctx, t.Namespace, req.Name, want); existing != nil || err != nil {
		return s.reuse(ctx, existing, req.SecretEnv, err)
	}
	active, err := s.countActive(ctx, t.Namespace, owner)
	if err != nil {
		return nil, false, err
	}
	if active >= s.cfg.MaxActivePerOwner {
		_ = s.record(ctx, "job.create", req.Name, "denied", "quota")
		return nil, false, fmt.Errorf("%w: %d of %d", ErrQuota, active, s.cfg.MaxActivePerOwner)
	}
	if err := s.Client.Create(ctx, want); err != nil {
		if apierrors.IsAlreadyExists(err) {
			// Created concurrently: the same rule applies.
			if existing, err := s.existing(ctx, t.Namespace, req.Name, want); existing != nil || err != nil {
				return s.reuse(ctx, existing, req.SecretEnv, err)
			}
		}
		_ = s.record(ctx, "job.create", req.Name, "error", err.Error())
		return nil, false, fmt.Errorf("create VibedJob: %w", err)
	}
	if err := s.storeSecretEnv(ctx, want, req.SecretEnv); err != nil {
		_ = s.record(ctx, "job.create", req.Name, "error", err.Error())
		return nil, false, err
	}
	if err := s.record(ctx, "job.create", req.Name, "ok", detail); err != nil {
		return nil, false, fmt.Errorf("created, but the audit failed: %w", err)
	}
	return want, true, nil
}

// reuse returns an existing job to a repeated create. The first create may
// have failed between the job and its Secret, so an unfinished job gets its
// Secret now if it has none.
func (s *Service) reuse(ctx context.Context, job *vibedv1.VibedJob, secretEnv []vibedv1.EnvVar, err error) (*vibedv1.VibedJob, bool, error) {
	if err != nil {
		return nil, false, err
	}
	if !job.Status.Finished() {
		if err := s.storeSecretEnv(ctx, job, secretEnv); err != nil {
			return nil, false, err
		}
	}
	return job, false, nil
}

// storeSecretEnv creates the Secret with the job's secret values, owned by
// the job so that it is deleted with it. A Secret that exists is left as it
// is. This only ever creates: the API server may not read Secrets.
func (s *Service) storeSecretEnv(ctx context.Context, job *vibedv1.VibedJob, env []vibedv1.EnvVar) error {
	if len(env) == 0 {
		return nil
	}
	data := make(map[string][]byte, len(env))
	for _, e := range env {
		data[e.Name] = []byte(e.Value)
	}
	immutable := true
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      vibedv1.JobSecretName(job),
			Namespace: job.Namespace,
			Labels:    map[string]string{vibedv1.LabelJob: job.Name},
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: vibedv1.GroupVersion.String(), Kind: "VibedJob", Name: job.Name, UID: job.UID,
			}},
		},
		Type:      corev1.SecretTypeOpaque,
		Immutable: &immutable,
		Data:      data,
	}
	if err := s.Client.Create(ctx, secret); err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("store the job's secret_env (creating the job again retries): %w", err)
	}
	return nil
}

// existing returns the stored job of that name when it matches want, nil
// when there is none, and ErrConflict when it differs.
func (s *Service) existing(ctx context.Context, ns, name string, want *vibedv1.VibedJob) (*vibedv1.VibedJob, error) {
	got := &vibedv1.VibedJob{}
	err := s.Client.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, got)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get VibedJob: %w", err)
	}
	stored := got.Spec
	stored.Stop = false
	if !reflect.DeepEqual(normalize(stored), normalize(want.Spec)) || !reflect.DeepEqual(got.Labels, want.Labels) {
		return nil, ErrConflict
	}
	return got, nil
}

// normalize makes nil and empty slices compare equal.
func normalize(s vibedv1.VibedJobSpec) vibedv1.VibedJobSpec {
	if len(s.Command) == 0 {
		s.Command = nil
	}
	if len(s.Args) == 0 {
		s.Args = nil
	}
	if len(s.Env) == 0 {
		s.Env = nil
	}
	if len(s.SecretEnv) == 0 {
		s.SecretEnv = nil
	}
	if len(s.Egress.AllowedHosts) == 0 {
		s.Egress.AllowedHosts = nil
	}
	if len(s.Egress.AllowedServices) == 0 {
		s.Egress.AllowedServices = nil
	}
	return s
}

func (s *Service) countActive(ctx context.Context, ns, owner string) (int, error) {
	var list vibedv1.VibedJobList
	if err := s.Client.List(ctx, &list, client.InNamespace(ns),
		client.MatchingLabels{vibedv1.LabelOwner: vibedv1.SanitizeLabel(owner)}); err != nil {
		return 0, fmt.Errorf("list VibedJobs: %w", err)
	}
	n := 0
	for i := range list.Items {
		if list.Items[i].Spec.Owner == owner && !list.Items[i].Status.Finished() {
			n++
		}
	}
	return n, nil
}

// Get returns the job if the caller may see it, else ErrNotFound.
func (s *Service) Get(ctx context.Context, owner, name string) (*vibedv1.VibedJob, error) {
	t, err := s.tenant(ctx)
	if err != nil {
		return nil, fmt.Errorf("resolve tenant: %w", err)
	}
	job := &vibedv1.VibedJob{}
	err = s.Client.Get(ctx, types.NamespacedName{Namespace: t.Namespace, Name: name}, job)
	if apierrors.IsNotFound(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get VibedJob: %w", err)
	}
	if !s.visible(ctx, job, owner) {
		return nil, ErrNotFound
	}
	return job, nil
}

func (s *Service) visible(ctx context.Context, job *vibedv1.VibedJob, owner string) bool {
	// A hive's scope comes first: no authorizer can widen it.
	if !inHiveScope(ctx, job) {
		return false
	}
	if authz.Replaces(s.Authz) {
		return s.authorize(ctx, authz.ActionJobGet, job, owner) == nil
	}
	// The owner check, and a narrowing Authorizer (a PDP) on top of it.
	return job.Spec.Owner == owner && s.authorize(ctx, authz.ActionJobGet, job, owner) == nil
}

// List returns the jobs the caller may see that match selector, sorted by
// name, after offset and up to limit (limit <= 0: all), and their total.
func (s *Service) List(ctx context.Context, owner string, selector labels.Selector, limit, offset int) ([]vibedv1.VibedJob, int, error) {
	t, err := s.tenant(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("resolve tenant: %w", err)
	}
	opts := []client.ListOption{client.InNamespace(t.Namespace)}
	if selector != nil && !selector.Empty() {
		opts = append(opts, client.MatchingLabelsSelector{Selector: selector})
	}
	var list vibedv1.VibedJobList
	if err := s.Client.List(ctx, &list, opts...); err != nil {
		return nil, 0, fmt.Errorf("list VibedJobs: %w", err)
	}
	out := make([]vibedv1.VibedJob, 0, len(list.Items))
	for i := range list.Items {
		if s.visible(ctx, &list.Items[i], owner) {
			out = append(out, list.Items[i])
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	total := len(out)
	if offset < 0 {
		offset = 0
	}
	if offset > total {
		offset = total
	}
	out = out[offset:]
	if limit > 0 && limit < len(out) {
		out = out[:limit]
	}
	return out, total, nil
}

// Stop asks the controller to stop the job. Stopping a finished or stopped
// job succeeds and changes nothing.
func (s *Service) Stop(ctx context.Context, owner, name string) (*vibedv1.VibedJob, error) {
	job, err := s.Get(ctx, owner, name)
	if err != nil {
		return nil, err
	}
	if err := s.authorize(ctx, authz.ActionJobStop, job, owner); err != nil {
		_ = s.record(ctx, "job.stop", name, "denied", err.Error())
		return nil, err
	}
	if job.Spec.Stop || job.Status.Finished() {
		return job, nil
	}
	patch := client.MergeFrom(job.DeepCopy())
	job.Spec.Stop = true
	if err := s.Client.Patch(ctx, job, patch); err != nil {
		_ = s.record(ctx, "job.stop", name, "error", err.Error())
		return nil, fmt.Errorf("stop VibedJob: %w", err)
	}
	if err := s.record(ctx, "job.stop", name, "ok", ""); err != nil {
		return nil, fmt.Errorf("stopped, but the audit failed: %w", err)
	}
	return job, nil
}

// Delete deletes the job and, through its owner reference, its Pod.
// Deleting a job that does not exist is ErrNotFound.
func (s *Service) Delete(ctx context.Context, owner, name string) error {
	job, err := s.Get(ctx, owner, name)
	if err != nil {
		return err
	}
	if err := s.authorize(ctx, authz.ActionJobDelete, job, owner); err != nil {
		_ = s.record(ctx, "job.delete", name, "denied", err.Error())
		return err
	}
	bg := metav1.DeletePropagationBackground
	if err := s.Client.Delete(ctx, job, &client.DeleteOptions{PropagationPolicy: &bg}); err != nil && !apierrors.IsNotFound(err) {
		_ = s.record(ctx, "job.delete", name, "error", err.Error())
		return fmt.Errorf("delete VibedJob: %w", err)
	}
	if err := s.record(ctx, "job.delete", name, "ok", ""); err != nil {
		return fmt.Errorf("deleted, but the audit failed: %w", err)
	}
	return nil
}

// Logs calls line for each line of the job's output, from the start, up to
// jobs.maxLogBytes. With follow it keeps reading until the container exits
// or ctx ends. The output stays readable after the job finishes, until it is
// deleted.
func (s *Service) Logs(ctx context.Context, owner, name string, follow bool, line func(string) error) error {
	if s.Clientset == nil {
		return errors.New("job logs unavailable: no kubernetes clientset configured")
	}
	job, err := s.Get(ctx, owner, name)
	if err != nil {
		return err
	}
	if job.Status.PodName == "" {
		return ErrNoPod
	}
	limit := s.cfg.MaxLogBytes
	stream, err := s.Clientset.CoreV1().Pods(job.Namespace).GetLogs(job.Status.PodName, &corev1.PodLogOptions{
		Container: vibedv1.JobContainerName, Follow: follow, LimitBytes: &limit,
	}).Stream(ctx)
	if apierrors.IsNotFound(err) {
		return ErrNoPod
	}
	if apierrors.IsBadRequest(err) {
		// The container has not started yet.
		return ErrNoPod
	}
	if err != nil {
		return fmt.Errorf("stream job logs: %w", err)
	}
	defer stream.Close()
	return scanLines(stream, line)
}

func scanLines(r io.Reader, line func(string) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		if err := line(sc.Text()); err != nil {
			return err
		}
	}
	return sc.Err()
}

func (s *Service) tenant(ctx context.Context) (tenant.Tenant, error) {
	var t tenant.Tenant
	if s.Tenants != nil {
		var err error
		if t, err = s.Tenants.Resolve(ctx); err != nil {
			return t, err
		}
	}
	if t.ID != "" && t.Namespace == "" {
		return t, fmt.Errorf("tenant %q resolved without a namespace", t.ID)
	}
	if t.Namespace == "" {
		t.Namespace = s.Namespace
	}
	return t, nil
}

func (s *Service) authorize(ctx context.Context, action authz.Action, job *vibedv1.VibedJob, owner string) error {
	if s.Authz == nil {
		return nil
	}
	res := authz.Resource{Kind: "job"}
	if job != nil {
		res.ID, res.Owner, res.Namespace = job.Name, job.Spec.Owner, job.Namespace
		res.Department = job.Labels[vibedv1.LabelDepartment]
	}
	return s.Authz.Authorize(ctx, authz.Request{
		Subject: owner, Role: vibedauth.RoleFromContext(ctx), Action: action, Resource: res,
	})
}

func (s *Service) record(ctx context.Context, action, target, outcome, detail string) error {
	if s.Audit == nil {
		return nil
	}
	return s.Audit.Record(ctx, action, target, outcome, detail)
}

// inHiveScope confines a caller with a hiveD Keeper token to its hive's jobs:
// a run token to the jobs of its Run, an operator token to those of its
// Colony, or all of the hive's with allColonies. Every value compared comes
// from the verified token and the labels vibeD set at create. Applied before
// the Authorizer, which can therefore narrow this but not widen it. Callers
// without a Keeper token are not affected.
func inHiveScope(ctx context.Context, job *vibedv1.VibedJob) bool {
	p, ok := vibedauth.HivePrincipalFromContext(ctx)
	if !ok {
		return true
	}
	l := job.Labels
	if job.Spec.Owner != p.UserID() || l[vibedv1.LabelHivedHive] != p.Hive {
		return false
	}
	if !p.AllColonies && l[vibedv1.LabelHivedColony] != p.Colony {
		return false
	}
	if p.Use == vibedauth.HivedUseRun && l[vibedv1.LabelHivedRun] != p.Run {
		return false
	}
	return true
}
