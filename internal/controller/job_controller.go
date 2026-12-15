package controller

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"

	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// Defaults and bounds the controller applies to a VibedJob spec. The API
// server resolves resources before it creates a job; these cover jobs
// created another way (kubectl).
const (
	DefaultJobStopGrace = 10 * time.Second
	DefaultJobCPU       = "500m"
	DefaultJobMemory    = "256Mi"
	jobTmpSize          = "64Mi"
	// jobSecretWait is how long a Pod may wait for the Secret with its
	// secretEnv. The API server creates that right after the job, and a client
	// whose create failed in between retries it.
	jobSecretWait = 2 * time.Minute
	// jobRefusedRetry is how long to wait before trying again to create a Pod
	// that was refused or whose Services are missing.
	jobRefusedRetry = 5 * time.Second
)

// JobReconciler runs each VibedJob as one Pod and reports the Pod's outcome
// on the job (docs/docs/adr/ADR-0002-run-to-completion-jobs.md). The Pod is
// owned by the job, so deleting the job deletes it; until then it is kept
// after it exits, which keeps its logs and exit code readable.
type JobReconciler struct {
	client.Client
	Scheme *runtime.Scheme
	// Pods reads job Pods. In a manager it is the job Pod cache (see
	// JobPodCacheOptions); in tests the client itself.
	Pods client.Reader
	// RuntimeClass is set on every job Pod when non-empty, such as a Kata
	// class. Empty runs jobs under the cluster default (no VM isolation).
	RuntimeClass string
	// NodeSelector and Tolerations place job Pods, such as on the nodes that
	// can run Kata.
	NodeSelector map[string]string
	Tolerations  []corev1.Toleration
	// NetworkPolicies makes the controller open each job's allowedServices with
	// a NetworkPolicy of its own. Set it when a NetworkPolicy denies job Pods
	// those connections; without one, a policy here would close everything else.
	NetworkPolicies bool
	// AllowedServices are the Services jobs may name in allowedServices, as
	// "namespace/service:port". The API server checks the same list; this
	// covers jobs created another way.
	AllowedServices []string
	// HTTPProxy is the egress proxy's URL, set in the environment of every job
	// when egress control is on.
	HTTPProxy string
	// Services reads Services. In a manager it is the uncached reader: the
	// manager's Service cache holds only vibeD's own. nil means the client.
	Services client.Reader
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

func (r *JobReconciler) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *JobReconciler) pods() client.Reader {
	if r.Pods != nil {
		return r.Pods
	}
	return r.Client
}

// JobPodCacheOptions scopes a cache to job Pods: those labeled vibed.dev/job,
// in any namespace. The manager's own Pod cache is scoped to warm-pool Pods
// (ManagerCacheOptions), so job Pods need a cache of their own.
func JobPodCacheOptions(scheme *runtime.Scheme) cache.Options {
	return cache.Options{
		Scheme: scheme,
		ByObject: map[client.Object]cache.ByObject{
			&corev1.Pod{}: {Label: labelExists(vibedv1.LabelJob)},
		},
	}
}

// SetupJobsWithManager registers the job controller and a cache for job Pods
// with mgr.
func (r *JobReconciler) SetupJobsWithManager(mgr ctrl.Manager) error {
	podCache, err := cache.New(mgr.GetConfig(), JobPodCacheOptions(mgr.GetScheme()))
	if err != nil {
		return fmt.Errorf("job pod cache: %w", err)
	}
	if err := mgr.Add(podCache); err != nil {
		return err
	}
	r.Pods = podCache
	return ctrl.NewControllerManagedBy(mgr).
		For(&vibedv1.VibedJob{}).
		WatchesRawSource(source.Kind(podCache, &corev1.Pod{},
			handler.TypedEnqueueRequestForOwner[*corev1.Pod](mgr.GetScheme(), mgr.GetRESTMapper(), &vibedv1.VibedJob{}, handler.OnlyControllerOwner()))).
		Named("vibedjob").
		Complete(r)
}

// Reconcile drives one VibedJob.
func (r *JobReconciler) Reconcile(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
	logger := log.FromContext(ctx).WithValues("vibedjob", req.NamespacedName)
	job := &vibedv1.VibedJob{}
	if err := r.Get(ctx, req.NamespacedName, job); err != nil {
		return reconcile.Result{}, client.IgnoreNotFound(err)
	}
	if !job.DeletionTimestamp.IsZero() || job.Status.Finished() {
		return reconcile.Result{}, nil
	}
	before := job.Status.DeepCopy()
	requeue, err := r.reconcileJob(ctx, job)
	if err != nil {
		return reconcile.Result{}, err
	}
	job.Status.ObservedGeneration = job.Generation
	if !jobStatusEqual(before, &job.Status) {
		if err := r.Status().Update(ctx, job); err != nil {
			return reconcile.Result{}, err
		}
		logger.V(1).Info("job status", "phase", job.Status.Phase, "reason", job.Status.Reason)
	}
	return reconcile.Result{RequeueAfter: requeue}, nil
}

func (r *JobReconciler) reconcileJob(ctx context.Context, job *vibedv1.VibedJob) (time.Duration, error) {
	pod := &corev1.Pod{}
	err := r.pods().Get(ctx, types.NamespacedName{Namespace: job.Namespace, Name: job.Name}, pod)
	switch {
	case apierrors.IsNotFound(err):
		return r.noPod(ctx, job)
	case err != nil:
		return 0, fmt.Errorf("get job pod: %w", err)
	}
	if !metav1.IsControlledBy(pod, job) {
		setJobFailed(job, vibedv1.JobReasonInvalid, fmt.Sprintf("a Pod named %q exists that this job does not own", pod.Name))
		return 0, nil
	}
	job.Status.PodName = pod.Name
	if pod.Status.PodIP != "" {
		job.Status.PodIP = pod.Status.PodIP
	}
	if job.Spec.Stop && !job.Status.Stopped && !podFinished(pod) {
		requeue, err := r.stop(ctx, job, pod)
		if err != nil || requeue > 0 {
			return requeue, err
		}
	}
	if missing := missingSecret(job, pod); missing != "" {
		job.Status.Phase = vibedv1.JobPending
		job.Status.Reason, job.Status.Message = vibedv1.JobReasonSecretMissing, missing
		if left := jobSecretWait - r.now().Sub(pod.CreationTimestamp.Time); left > 0 {
			return left, nil
		}
		setJobFailed(job, vibedv1.JobReasonSecretMissing, missing)
		if err := r.Delete(ctx, pod); err != nil && !apierrors.IsNotFound(err) {
			return 0, fmt.Errorf("delete job pod: %w", err)
		}
		return 0, nil
	}
	if neverStarts := observePod(job, pod); neverStarts {
		// The container can never start (see pendingReason). Its Pod holds
		// resources and has no output, so it goes. A Pod whose container ran
		// is always kept, for its logs.
		if err := r.Delete(ctx, pod); err != nil && !apierrors.IsNotFound(err) {
			return 0, fmt.Errorf("delete job pod: %w", err)
		}
	}
	return 0, nil
}

// noPod handles a job whose Pod does not exist: it creates it, or reports
// that it was lost or that the job was stopped before it started.
func (r *JobReconciler) noPod(ctx context.Context, job *vibedv1.VibedJob) (time.Duration, error) {
	if job.Status.PodName != "" {
		setJobFailed(job, vibedv1.JobReasonPodLost, "the job's Pod was deleted before the job finished")
		return 0, nil
	}
	if job.Spec.Stop {
		job.Status.Stopped = true
		setJobFailed(job, vibedv1.JobReasonStopped, "stopped before it started")
		return 0, nil
	}
	for _, ref := range job.Spec.Egress.AllowedServices {
		if !slices.Contains(r.AllowedServices, ref) {
			setJobFailed(job, vibedv1.JobReasonInvalid, fmt.Sprintf("service %q is not allowed by the operator (jobs.allowedServices)", ref))
			return 0, nil
		}
	}
	if missing, err := r.openServices(ctx, job); err != nil {
		return 0, err
	} else if missing != "" {
		job.Status.Phase = vibedv1.JobPending
		job.Status.Reason, job.Status.Message = vibedv1.JobReasonServiceMissing, missing
		return jobRefusedRetry, nil
	}
	pod, err := r.jobPod(job)
	if err != nil {
		setJobFailed(job, vibedv1.JobReasonInvalid, err.Error())
		return 0, nil
	}
	if err := r.Create(ctx, pod); err != nil && !apierrors.IsAlreadyExists(err) {
		if apierrors.IsInvalid(err) {
			setJobFailed(job, vibedv1.JobReasonInvalid, fmt.Sprintf("the Pod was refused: %v", err))
			return 0, nil
		}
		if apierrors.IsForbidden(err) {
			// Often passes: a full ResourceQuota, or a new namespace that has
			// no default service account yet.
			job.Status.Phase = vibedv1.JobPending
			job.Status.Reason = vibedv1.JobReasonPodRefused
			job.Status.Message = err.Error()
			return jobRefusedRetry, nil
		}
		return 0, fmt.Errorf("create job pod: %w", err)
	}
	job.Status.Phase = vibedv1.JobPending
	job.Status.Reason = ""
	job.Status.Message = ""
	job.Status.PodName = pod.Name
	return 0, nil
}

func (r *JobReconciler) services() client.Reader {
	if r.Services != nil {
		return r.Services
	}
	return r.Client
}

// openServices creates the NetworkPolicy that lets the job's Pod connect to its
// allowedServices. A NetworkPolicy applies to Pods, not Services, so it names
// the Pods each Service selects now, and the port they listen on. missing says
// which Service cannot be resolved yet.
func (r *JobReconciler) openServices(ctx context.Context, job *vibedv1.VibedJob) (missing string, err error) {
	if !r.NetworkPolicies || len(job.Spec.Egress.AllowedServices) == 0 {
		return "", nil
	}
	var rules []networkingv1.NetworkPolicyEgressRule
	for _, entry := range job.Spec.Egress.AllowedServices {
		ref, err := vibedv1.ParseJobServiceRef(entry)
		if err != nil {
			return err.Error(), nil
		}
		svc := &corev1.Service{}
		if err := r.services().Get(ctx, types.NamespacedName{Namespace: ref.Namespace, Name: ref.Name}, svc); apierrors.IsNotFound(err) {
			return fmt.Sprintf("service %s does not exist", entry), nil
		} else if err != nil {
			return "", fmt.Errorf("get service %s: %w", entry, err)
		}
		// Without a selector the rule would open every Pod of the namespace.
		if len(svc.Spec.Selector) == 0 || svc.Spec.Type == corev1.ServiceTypeExternalName {
			return fmt.Sprintf("service %s selects no Pods", entry), nil
		}
		var ports []networkingv1.NetworkPolicyPort
		for _, p := range svc.Spec.Ports {
			if p.Port != ref.Port {
				continue
			}
			proto, target := p.Protocol, p.TargetPort
			if proto == "" {
				proto = corev1.ProtocolTCP
			}
			if target.Type == intstr.Int && target.IntVal == 0 {
				target = intstr.FromInt32(p.Port)
			}
			ports = append(ports, networkingv1.NetworkPolicyPort{Protocol: &proto, Port: &target})
		}
		if len(ports) == 0 {
			return fmt.Sprintf("service %s has no port %d", entry, ref.Port), nil
		}
		rules = append(rules, networkingv1.NetworkPolicyEgressRule{
			Ports: ports,
			To: []networkingv1.NetworkPolicyPeer{{
				NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{corev1.LabelMetadataName: ref.Namespace}},
				PodSelector:       &metav1.LabelSelector{MatchLabels: svc.Spec.Selector},
			}},
		})
	}
	np := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "vjob-" + string(job.UID),
			Namespace: job.Namespace,
			Labels:    map[string]string{vibedv1.LabelJob: job.Name},
		},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{vibedv1.LabelJob: job.Name}},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
			Egress:      rules,
		},
	}
	if err := controllerutil.SetControllerReference(job, np, r.Scheme); err != nil {
		return "", fmt.Errorf("owner reference: %w", err)
	}
	if err := r.Create(ctx, np); err != nil && !apierrors.IsAlreadyExists(err) {
		return "", fmt.Errorf("create job network policy: %w", err)
	}
	return "", nil
}

// proxyEnv points the job's HTTP clients at the egress proxy, except for its
// allowedServices, which it reaches directly. Variables the job sets itself
// are left to it.
func (r *JobReconciler) proxyEnv(job *vibedv1.VibedJob, own []corev1.EnvVar) []corev1.EnvVar {
	if r.HTTPProxy == "" {
		return nil
	}
	direct := []string{"localhost", "127.0.0.1"}
	for _, entry := range job.Spec.Egress.AllowedServices {
		if ref, err := vibedv1.ParseJobServiceRef(entry); err == nil {
			host := ref.Name + "." + ref.Namespace
			direct = append(direct, host, host+".svc", host+".svc.cluster.local")
			if ref.Namespace == job.Namespace {
				direct = append(direct, ref.Name)
			}
		}
	}
	noProxy := strings.Join(direct, ",")
	var out []corev1.EnvVar
	// Both cases, since libraries differ on which they read.
	for _, e := range []corev1.EnvVar{
		{Name: "HTTP_PROXY", Value: r.HTTPProxy}, {Name: "HTTPS_PROXY", Value: r.HTTPProxy}, {Name: "NO_PROXY", Value: noProxy},
		{Name: "http_proxy", Value: r.HTTPProxy}, {Name: "https_proxy", Value: r.HTTPProxy}, {Name: "no_proxy", Value: noProxy},
	} {
		if !slices.ContainsFunc(own, func(o corev1.EnvVar) bool { return o.Name == e.Name }) {
			out = append(out, e)
		}
	}
	return out
}

// stop makes the kubelet stop the Pod by setting its active deadline to the
// time it has already run. The kubelet sends SIGTERM, and SIGKILL after the
// grace period, and the Pod stays with its logs and exit code. A deadline
// can only be set once the Pod has a start time, so until then stop asks to
// be called again.
func (r *JobReconciler) stop(ctx context.Context, job *vibedv1.VibedJob, pod *corev1.Pod) (time.Duration, error) {
	if pod.Status.StartTime == nil {
		return time.Second, nil
	}
	ran := int64(r.now().Sub(pod.Status.StartTime.Time).Seconds())
	if ran < 1 {
		ran = 1
	}
	if pod.Spec.ActiveDeadlineSeconds == nil || *pod.Spec.ActiveDeadlineSeconds > ran {
		patch := client.MergeFrom(pod.DeepCopy())
		pod.Spec.ActiveDeadlineSeconds = &ran
		if err := r.Patch(ctx, pod, patch); err != nil {
			if apierrors.IsNotFound(err) {
				return 0, nil
			}
			return 0, fmt.Errorf("stop job pod: %w", err)
		}
	}
	job.Status.Stopped = true
	return 0, nil
}

// missingSecret returns the kubelet's message when the container waits for
// the job's secretEnv Secret, else "".
func missingSecret(job *vibedv1.VibedJob, pod *corev1.Pod) string {
	if len(job.Spec.SecretEnv) == 0 || podFinished(pod) {
		return ""
	}
	for _, cs := range pod.Status.ContainerStatuses {
		if w := cs.State.Waiting; cs.Name == vibedv1.JobContainerName && w != nil &&
			w.Reason == "CreateContainerConfigError" && strings.Contains(w.Message, vibedv1.JobSecretName(job)) {
			return w.Message
		}
	}
	return ""
}

func podFinished(pod *corev1.Pod) bool {
	return pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed
}

// observePod copies the Pod's state onto the job. It reports whether the
// container can never start.
func observePod(job *vibedv1.VibedJob, pod *corev1.Pod) (neverStarts bool) {
	var cs *corev1.ContainerStatus
	for i := range pod.Status.ContainerStatuses {
		if pod.Status.ContainerStatuses[i].Name == vibedv1.JobContainerName {
			cs = &pod.Status.ContainerStatuses[i]
		}
	}
	if cs != nil && cs.State.Running != nil {
		t := cs.State.Running.StartedAt
		job.Status.StartedAt = &t
	}
	if cs != nil && cs.State.Terminated != nil {
		term := cs.State.Terminated
		code := term.ExitCode
		job.Status.ExitCode = &code
		job.Status.OOMKilled = term.Reason == "OOMKilled"
		if !term.StartedAt.IsZero() {
			t := term.StartedAt
			job.Status.StartedAt = &t
		}
		t := term.FinishedAt
		job.Status.FinishedAt = &t
		switch {
		case job.Status.Stopped:
			setJobFailed(job, vibedv1.JobReasonStopped, fmt.Sprintf("stopped; exited with code %d", code))
		case job.Status.OOMKilled:
			setJobFailed(job, vibedv1.JobReasonOOMKilled, "killed for exceeding its memory limit")
		case pod.Status.Reason == "DeadlineExceeded":
			setJobFailed(job, vibedv1.JobReasonDeadline, fmt.Sprintf("ran past its active deadline; exited with code %d", code))
		case code == 0:
			job.Status.Phase = vibedv1.JobSucceeded
			job.Status.Reason = vibedv1.JobReasonExited
			job.Status.Message = "exited with code 0"
		default:
			setJobFailed(job, vibedv1.JobReasonExited, fmt.Sprintf("exited with code %d", code))
		}
		return false
	}
	if pod.Status.Phase == corev1.PodFailed {
		// Failed without the container ever terminating: evicted, or its
		// deadline passed before it started.
		reason := vibedv1.JobReasonPodFailed
		if pod.Status.Reason == "DeadlineExceeded" {
			reason = vibedv1.JobReasonDeadline
		}
		if job.Status.Stopped {
			reason = vibedv1.JobReasonStopped
		}
		setJobFailed(job, reason, strings.TrimSpace(pod.Status.Reason+" "+pod.Status.Message))
		return false
	}
	if cs != nil && cs.State.Running != nil {
		job.Status.Phase = vibedv1.JobRunning
		job.Status.Reason = ""
		job.Status.Message = ""
		return false
	}
	reason, message, permanent := pendingReason(pod, cs)
	if permanent {
		setJobFailed(job, reason, message)
		return true
	}
	job.Status.Phase = vibedv1.JobPending
	job.Status.Reason, job.Status.Message = reason, message
	return false
}

// pendingReason says why a Pod has not started its container, when the
// Pod says so, and whether it never will. The one object a job Pod refers to
// that could appear later is its Secret (see missingSecret), so any other
// container config error is permanent, such as an image that runs as root.
// Pull errors may pass.
func pendingReason(pod *corev1.Pod, cs *corev1.ContainerStatus) (reason, message string, permanent bool) {
	if cs != nil && cs.State.Waiting != nil {
		w := cs.State.Waiting
		switch w.Reason {
		case "ErrImagePull", "ImagePullBackOff":
			return vibedv1.JobReasonImagePull, w.Message, false
		case "InvalidImageName":
			return vibedv1.JobReasonImagePull, w.Message, true
		case "CreateContainerConfigError", "CreateContainerError":
			return vibedv1.JobReasonInvalid, w.Message, true
		}
	}
	for _, c := range pod.Status.Conditions {
		if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse && c.Reason == corev1.PodReasonUnschedulable {
			return vibedv1.JobReasonUnschedulable, c.Message, false
		}
	}
	return "", "", false
}

func setJobFailed(job *vibedv1.VibedJob, reason, message string) {
	job.Status.Phase = vibedv1.JobFailed
	job.Status.Reason = reason
	job.Status.Message = message
}

func jobStatusEqual(a, b *vibedv1.VibedJobStatus) bool {
	return a.Phase == b.Phase && a.Reason == b.Reason && a.Message == b.Message &&
		equalInt32Ptr(a.ExitCode, b.ExitCode) && a.OOMKilled == b.OOMKilled &&
		a.Stopped == b.Stopped && a.PodName == b.PodName && a.PodIP == b.PodIP &&
		equalTime(a.StartedAt, b.StartedAt) && equalTime(a.FinishedAt, b.FinishedAt) &&
		a.ObservedGeneration == b.ObservedGeneration
}

func equalInt32Ptr(a, b *int32) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func equalTime(a, b *metav1.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(b)
}

// jobPod builds the Pod for a job. It refuses a spec it cannot turn into a
// valid Pod rather than letting the API server do it piecemeal.
func (r *JobReconciler) jobPod(job *vibedv1.VibedJob) (*corev1.Pod, error) {
	res, err := jobResources(job.Spec.Resources)
	if err != nil {
		return nil, err
	}
	grace := DefaultJobStopGrace
	if job.Spec.StopGracePeriod != "" {
		if grace, err = time.ParseDuration(job.Spec.StopGracePeriod); err != nil || grace < 0 || grace > vibedv1.MaxJobStopGrace {
			return nil, fmt.Errorf("spec.stopGracePeriod %q: want a duration from 0s to %s", job.Spec.StopGracePeriod, vibedv1.MaxJobStopGrace)
		}
	}
	graceSeconds := int64(grace / time.Second)
	var deadline *int64
	if job.Spec.ActiveDeadline != "" {
		d, err := time.ParseDuration(job.Spec.ActiveDeadline)
		if err != nil || d < time.Second {
			return nil, fmt.Errorf("spec.activeDeadline %q: want a duration of at least 1s", job.Spec.ActiveDeadline)
		}
		s := int64(d / time.Second)
		deadline = &s
	}
	env := make([]corev1.EnvVar, 0, len(job.Spec.Env))
	for _, e := range job.Spec.Env {
		env = append(env, corev1.EnvVar{Name: e.Name, Value: e.Value})
	}
	for _, name := range job.Spec.SecretEnv {
		env = append(env, corev1.EnvVar{Name: name, ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: vibedv1.JobSecretName(job)}, Key: name,
		}}})
	}
	env = append(r.proxyEnv(job, env), env...)
	podLabels := map[string]string{}
	for k, v := range job.Labels {
		if !vibedv1.ReservedLabel(k) || k == vibedv1.LabelOwner || k == vibedv1.LabelDepartment || k == vibedv1.LabelTenant {
			podLabels[k] = v
		}
	}
	podLabels[vibedv1.LabelJob] = job.Name
	for k, v := range podLabels {
		if msgs := validation.IsQualifiedName(k); len(msgs) > 0 {
			return nil, fmt.Errorf("label %q: %s", k, strings.Join(msgs, "; "))
		}
		if msgs := validation.IsValidLabelValue(v); len(msgs) > 0 {
			return nil, fmt.Errorf("label %q value: %s", k, strings.Join(msgs, "; "))
		}
	}
	no, yes := false, true
	var runtimeClass *string
	if r.RuntimeClass != "" {
		rc := r.RuntimeClass
		runtimeClass = &rc
	}
	tmp := resource.MustParse(jobTmpSize)
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      job.Name,
			Namespace: job.Namespace,
			Labels:    podLabels,
		},
		Spec: corev1.PodSpec{
			RestartPolicy:                 corev1.RestartPolicyNever,
			RuntimeClassName:              runtimeClass,
			NodeSelector:                  r.NodeSelector,
			Tolerations:                   r.Tolerations,
			AutomountServiceAccountToken:  &no,
			EnableServiceLinks:            &no,
			TerminationGracePeriodSeconds: &graceSeconds,
			ActiveDeadlineSeconds:         deadline,
			SecurityContext: &corev1.PodSecurityContext{
				RunAsNonRoot:   &yes,
				SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
			},
			Containers: []corev1.Container{{
				Name:      vibedv1.JobContainerName,
				Image:     job.Spec.Image,
				Command:   job.Spec.Command,
				Args:      job.Spec.Args,
				Env:       env,
				Resources: corev1.ResourceRequirements{Requests: res, Limits: res},
				SecurityContext: &corev1.SecurityContext{
					AllowPrivilegeEscalation: &no,
					ReadOnlyRootFilesystem:   &yes,
					Privileged:               &no,
					Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
				},
				VolumeMounts: []corev1.VolumeMount{{Name: "tmp", MountPath: "/tmp"}},
			}},
			Volumes: []corev1.Volume{{
				Name:         "tmp",
				VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{SizeLimit: &tmp}},
			}},
		},
	}
	if err := controllerutil.SetControllerReference(job, pod, r.Scheme); err != nil {
		return nil, fmt.Errorf("owner reference: %w", err)
	}
	return pod, nil
}

// jobResources resolves a job's CPU and memory, applying the defaults.
func jobResources(in vibedv1.JobResources) (corev1.ResourceList, error) {
	cpu, mem := in.CPU, in.Memory
	if cpu == "" {
		cpu = DefaultJobCPU
	}
	if mem == "" {
		mem = DefaultJobMemory
	}
	c, err := resource.ParseQuantity(cpu)
	if err != nil || c.Sign() <= 0 {
		return nil, fmt.Errorf("spec.resources.cpu %q: want a positive quantity", cpu)
	}
	m, err := resource.ParseQuantity(mem)
	if err != nil || m.Sign() <= 0 {
		return nil, fmt.Errorf("spec.resources.memory %q: want a positive quantity", mem)
	}
	return corev1.ResourceList{corev1.ResourceCPU: c, corev1.ResourceMemory: m}, nil
}
