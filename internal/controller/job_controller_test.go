package controller

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

var jobClock = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

func jobScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	if err := vibedv1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	return s
}

func newJob(mut ...func(*vibedv1.VibedJob)) *vibedv1.VibedJob {
	j := &vibedv1.VibedJob{
		ObjectMeta: metav1.ObjectMeta{
			Name: "cell-1", Namespace: "vibed-apps", UID: "job-uid", Generation: 1,
			Labels: map[string]string{"hived.dev/run": "r1", vibedv1.LabelOwner: "hived"},
		},
		Spec: vibedv1.VibedJobSpec{
			Owner: "hived", Image: "ghcr.io/x/drone@sha256:abc",
			Args: []string{"run"},
			Env:  []vibedv1.EnvVar{{Name: "A", Value: "1"}},
		},
	}
	for _, m := range mut {
		m(j)
	}
	return j
}

func newJobReconciler(t *testing.T, objs ...client.Object) *JobReconciler {
	t.Helper()
	s := jobScheme(t)
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(objs...).
		WithStatusSubresource(&vibedv1.VibedJob{}, &corev1.Pod{}).Build()
	return &JobReconciler{Client: c, Scheme: s, RuntimeClass: "kata-qemu", Now: func() time.Time { return jobClock }}
}

func reconcileJob(t *testing.T, r *JobReconciler, name string) (*vibedv1.VibedJob, reconcile.Result) {
	t.Helper()
	key := types.NamespacedName{Namespace: "vibed-apps", Name: name}
	res, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: key})
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	got := &vibedv1.VibedJob{}
	if err := r.Get(context.Background(), key, got); err != nil {
		t.Fatal(err)
	}
	return got, res
}

func jobPodOf(t *testing.T, r *JobReconciler, name string) *corev1.Pod {
	t.Helper()
	pod := &corev1.Pod{}
	if err := r.Get(context.Background(), types.NamespacedName{Namespace: "vibed-apps", Name: name}, pod); err != nil {
		t.Fatalf("get pod: %v", err)
	}
	return pod
}

// setPodStatus writes a Pod status as the kubelet would.
func setPodStatus(t *testing.T, r *JobReconciler, name string, st corev1.PodStatus) {
	t.Helper()
	pod := jobPodOf(t, r, name)
	pod.Status = st
	if err := r.Status().Update(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
}

func TestJobCreatesAHardenedPod(t *testing.T) {
	r := newJobReconciler(t, newJob(func(j *vibedv1.VibedJob) {
		j.Spec.ActiveDeadline = "30m"
		j.Spec.StopGracePeriod = "3s"
		j.Spec.Resources = vibedv1.JobResources{CPU: "1", Memory: "512Mi"}
	}))
	r.NodeSelector = map[string]string{"vibed.dev/sandbox-node": "true"}
	r.Tolerations = []corev1.Toleration{{Key: "vibed.dev/sandbox", Operator: corev1.TolerationOpExists}}
	job, _ := reconcileJob(t, r, "cell-1")
	if job.Status.Phase != vibedv1.JobPending || job.Status.PodName != "cell-1" {
		t.Fatalf("status %+v", job.Status)
	}
	pod := jobPodOf(t, r, "cell-1")
	if !metav1.IsControlledBy(pod, job) {
		t.Fatal("the Pod is not owned by the job")
	}
	spec := pod.Spec
	c := spec.Containers[0]
	switch {
	case spec.RestartPolicy != corev1.RestartPolicyNever:
		t.Fatal("restartPolicy")
	case spec.RuntimeClassName == nil || *spec.RuntimeClassName != "kata-qemu":
		t.Fatal("runtimeClassName")
	case spec.AutomountServiceAccountToken == nil || *spec.AutomountServiceAccountToken:
		t.Fatal("service account token mounted")
	case spec.EnableServiceLinks == nil || *spec.EnableServiceLinks:
		t.Fatal("service links")
	case *spec.TerminationGracePeriodSeconds != 3 || *spec.ActiveDeadlineSeconds != 1800:
		t.Fatal("grace or deadline")
	case spec.SecurityContext.RunAsNonRoot == nil || !*spec.SecurityContext.RunAsNonRoot:
		t.Fatal("runAsNonRoot")
	case c.Image != "ghcr.io/x/drone@sha256:abc" || c.Args[0] != "run" || c.Env[0].Name != "A":
		t.Fatal("container")
	case *c.SecurityContext.AllowPrivilegeEscalation || !*c.SecurityContext.ReadOnlyRootFilesystem || c.SecurityContext.Capabilities.Drop[0] != "ALL":
		t.Fatal("container security context")
	case c.Resources.Limits.Cpu().String() != "1" || c.Resources.Requests.Memory().String() != "512Mi":
		t.Fatal("resources")
	case len(c.Ports) != 0:
		t.Fatal("a job exposes no port")
	case spec.NodeSelector["vibed.dev/sandbox-node"] != "true" || spec.Tolerations[0].Key != "vibed.dev/sandbox":
		t.Fatal("placement")
	}
	if pod.Labels[vibedv1.LabelJob] != "cell-1" || pod.Labels["hived.dev/run"] != "r1" || pod.Labels[vibedv1.LabelOwner] != "hived" {
		t.Fatalf("pod labels %v", pod.Labels)
	}
	if _, ok := pod.Labels["vibed.dev/template"]; ok {
		t.Fatal("a job Pod must not match the sandbox NetworkPolicy")
	}
}

func TestJobDefaultsResources(t *testing.T) {
	r := newJobReconciler(t, newJob())
	reconcileJob(t, r, "cell-1")
	c := jobPodOf(t, r, "cell-1").Spec.Containers[0]
	if c.Resources.Limits.Cpu().String() != DefaultJobCPU || c.Resources.Limits.Memory().String() != DefaultJobMemory {
		t.Fatalf("resources %v", c.Resources)
	}
}

func TestJobFollowsItsPod(t *testing.T) {
	started := metav1.NewTime(jobClock.Add(-time.Minute))
	finished := metav1.NewTime(jobClock)
	term := func(code int32, reason string) corev1.PodStatus {
		return corev1.PodStatus{Phase: corev1.PodFailed, ContainerStatuses: []corev1.ContainerStatus{{
			Name: vibedv1.JobContainerName,
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
				ExitCode: code, Reason: reason, StartedAt: started, FinishedAt: finished,
			}},
		}}}
	}
	for _, tc := range []struct {
		name       string
		status     corev1.PodStatus
		phase      vibedv1.JobPhase
		reason     string
		exit       *int32
		oom        bool
		finishedAt bool
	}{
		{"running", corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{
			Name: vibedv1.JobContainerName, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: started}},
		}}}, vibedv1.JobRunning, "", nil, false, false},
		{"succeeded", func() corev1.PodStatus { s := term(0, "Completed"); s.Phase = corev1.PodSucceeded; return s }(),
			vibedv1.JobSucceeded, vibedv1.JobReasonExited, ptr32(0), false, true},
		{"failed", term(3, "Error"), vibedv1.JobFailed, vibedv1.JobReasonExited, ptr32(3), false, true},
		{"out of memory", term(137, "OOMKilled"), vibedv1.JobFailed, vibedv1.JobReasonOOMKilled, ptr32(137), true, true},
		{"deadline", func() corev1.PodStatus { s := term(143, "Error"); s.Reason = "DeadlineExceeded"; return s }(),
			vibedv1.JobFailed, vibedv1.JobReasonDeadline, ptr32(143), false, true},
		{"evicted", corev1.PodStatus{Phase: corev1.PodFailed, Reason: "Evicted", Message: "low memory"},
			vibedv1.JobFailed, vibedv1.JobReasonPodFailed, nil, false, false},
		{"image pull", corev1.PodStatus{Phase: corev1.PodPending, ContainerStatuses: []corev1.ContainerStatus{{
			Name: vibedv1.JobContainerName, State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff", Message: "not found"}},
		}}}, vibedv1.JobPending, vibedv1.JobReasonImagePull, nil, false, false},
		{"unschedulable", corev1.PodStatus{Phase: corev1.PodPending, Conditions: []corev1.PodCondition{{
			Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: corev1.PodReasonUnschedulable, Message: "no kvm",
		}}}, vibedv1.JobPending, vibedv1.JobReasonUnschedulable, nil, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newJobReconciler(t, newJob())
			reconcileJob(t, r, "cell-1")
			setPodStatus(t, r, "cell-1", tc.status)
			job, _ := reconcileJob(t, r, "cell-1")
			s := job.Status
			if s.Phase != tc.phase || s.Reason != tc.reason || s.OOMKilled != tc.oom || !equalInt32Ptr(s.ExitCode, tc.exit) {
				t.Fatalf("status %+v", s)
			}
			if (s.FinishedAt != nil) != tc.finishedAt {
				t.Fatalf("finishedAt %v", s.FinishedAt)
			}
			if tc.phase == vibedv1.JobRunning && (s.StartedAt == nil || !s.StartedAt.Equal(&started)) {
				t.Fatalf("startedAt %v", s.StartedAt)
			}
		})
	}
}

func ptr32(v int32) *int32 { return &v }

func TestAContainerThatCanNeverStartFailsTheJob(t *testing.T) {
	for reason, want := range map[string]string{
		"CreateContainerConfigError": vibedv1.JobReasonInvalid,
		"InvalidImageName":           vibedv1.JobReasonImagePull,
	} {
		t.Run(reason, func(t *testing.T) {
			r := newJobReconciler(t, newJob())
			reconcileJob(t, r, "cell-1")
			setPodStatus(t, r, "cell-1", corev1.PodStatus{Phase: corev1.PodPending, ContainerStatuses: []corev1.ContainerStatus{{
				Name:  vibedv1.JobContainerName,
				State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason, Message: "image will run as root"}},
			}}})
			job, _ := reconcileJob(t, r, "cell-1")
			if job.Status.Phase != vibedv1.JobFailed || job.Status.Reason != want || !strings.Contains(job.Status.Message, "root") {
				t.Fatalf("status %+v", job.Status)
			}
			if err := r.Get(context.Background(), types.NamespacedName{Namespace: "vibed-apps", Name: "cell-1"}, &corev1.Pod{}); !apierrors.IsNotFound(err) {
				t.Fatal("the Pod that can never start was kept")
			}
		})
	}
}

// The kubelet may report a terminated container before it moves the Pod's
// phase on. The Pod is kept: it has the job's output.
func TestAnExitSeenBeforeThePodPhaseKeepsThePod(t *testing.T) {
	r := newJobReconciler(t, newJob())
	reconcileJob(t, r, "cell-1")
	setPodStatus(t, r, "cell-1", corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{
		Name:  vibedv1.JobContainerName,
		State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 137, Reason: "OOMKilled"}},
	}}})
	job, _ := reconcileJob(t, r, "cell-1")
	if job.Status.Reason != vibedv1.JobReasonOOMKilled {
		t.Fatalf("status %+v", job.Status)
	}
	jobPodOf(t, r, "cell-1")
}

func TestAFinishedJobKeepsItsPod(t *testing.T) {
	r := newJobReconciler(t, newJob())
	reconcileJob(t, r, "cell-1")
	setPodStatus(t, r, "cell-1", corev1.PodStatus{Phase: corev1.PodSucceeded, ContainerStatuses: []corev1.ContainerStatus{{
		Name: vibedv1.JobContainerName, State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0}},
	}}})
	reconcileJob(t, r, "cell-1")
	// Deleting the Pod after the job finished changes nothing: the outcome
	// was recorded.
	if err := r.Delete(context.Background(), jobPodOf(t, r, "cell-1")); err != nil {
		t.Fatal(err)
	}
	job, _ := reconcileJob(t, r, "cell-1")
	if job.Status.Phase != vibedv1.JobSucceeded {
		t.Fatalf("phase %s", job.Status.Phase)
	}
	if err := r.Get(context.Background(), types.NamespacedName{Namespace: "vibed-apps", Name: "cell-1"}, &corev1.Pod{}); !apierrors.IsNotFound(err) {
		t.Fatal("a finished job re-created its Pod")
	}
}

func TestStopSetsTheDeadlineAndKeepsThePod(t *testing.T) {
	r := newJobReconciler(t, newJob())
	reconcileJob(t, r, "cell-1")
	start := metav1.NewTime(jobClock.Add(-90 * time.Second))
	setPodStatus(t, r, "cell-1", corev1.PodStatus{Phase: corev1.PodRunning, StartTime: &start, ContainerStatuses: []corev1.ContainerStatus{{
		Name: vibedv1.JobContainerName, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: start}},
	}}})
	job := &vibedv1.VibedJob{}
	_ = r.Get(context.Background(), types.NamespacedName{Namespace: "vibed-apps", Name: "cell-1"}, job)
	job.Spec.Stop = true
	if err := r.Update(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	job, _ = reconcileJob(t, r, "cell-1")
	pod := jobPodOf(t, r, "cell-1")
	if pod.Spec.ActiveDeadlineSeconds == nil || *pod.Spec.ActiveDeadlineSeconds != 90 {
		t.Fatalf("deadline %v", pod.Spec.ActiveDeadlineSeconds)
	}
	if !job.Status.Stopped || job.Status.Phase != vibedv1.JobRunning {
		t.Fatalf("status %+v", job.Status)
	}
	setPodStatus(t, r, "cell-1", corev1.PodStatus{Phase: corev1.PodFailed, Reason: "DeadlineExceeded", ContainerStatuses: []corev1.ContainerStatus{{
		Name: vibedv1.JobContainerName, State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 143}},
	}}})
	job, _ = reconcileJob(t, r, "cell-1")
	if job.Status.Phase != vibedv1.JobFailed || job.Status.Reason != vibedv1.JobReasonStopped || *job.Status.ExitCode != 143 {
		t.Fatalf("status %+v", job.Status)
	}
}

func TestStopBeforeThePodStartsWaits(t *testing.T) {
	r := newJobReconciler(t, newJob())
	reconcileJob(t, r, "cell-1")
	job := &vibedv1.VibedJob{}
	_ = r.Get(context.Background(), types.NamespacedName{Namespace: "vibed-apps", Name: "cell-1"}, job)
	job.Spec.Stop = true
	_ = r.Update(context.Background(), job)
	job, res := reconcileJob(t, r, "cell-1")
	if job.Status.Stopped || res.RequeueAfter == 0 {
		t.Fatalf("stop before a start time: stopped %v, requeue %v", job.Status.Stopped, res.RequeueAfter)
	}
}

func TestStopBeforeThePodExists(t *testing.T) {
	r := newJobReconciler(t, newJob(func(j *vibedv1.VibedJob) { j.Spec.Stop = true }))
	job, _ := reconcileJob(t, r, "cell-1")
	if job.Status.Phase != vibedv1.JobFailed || job.Status.Reason != vibedv1.JobReasonStopped || !job.Status.Stopped {
		t.Fatalf("status %+v", job.Status)
	}
	if err := r.Get(context.Background(), types.NamespacedName{Namespace: "vibed-apps", Name: "cell-1"}, &corev1.Pod{}); !apierrors.IsNotFound(err) {
		t.Fatal("a stopped job created a Pod")
	}
}

func TestALostPodFailsTheJob(t *testing.T) {
	r := newJobReconciler(t, newJob())
	reconcileJob(t, r, "cell-1")
	if err := r.Delete(context.Background(), jobPodOf(t, r, "cell-1")); err != nil {
		t.Fatal(err)
	}
	job, _ := reconcileJob(t, r, "cell-1")
	if job.Status.Phase != vibedv1.JobFailed || job.Status.Reason != vibedv1.JobReasonPodLost {
		t.Fatalf("status %+v", job.Status)
	}
}

func TestAForeignPodIsNotAdopted(t *testing.T) {
	foreign := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "cell-1", Namespace: "vibed-apps"}}
	r := newJobReconciler(t, newJob(), foreign)
	job, _ := reconcileJob(t, r, "cell-1")
	if job.Status.Phase != vibedv1.JobFailed || job.Status.Reason != vibedv1.JobReasonInvalid {
		t.Fatalf("status %+v", job.Status)
	}
}

func TestAnInvalidSpecFailsWithoutAPod(t *testing.T) {
	for name, mut := range map[string]func(*vibedv1.VibedJob){
		"cpu":       func(j *vibedv1.VibedJob) { j.Spec.Resources.CPU = "lots" },
		"memory":    func(j *vibedv1.VibedJob) { j.Spec.Resources.Memory = "-1" },
		"grace":     func(j *vibedv1.VibedJob) { j.Spec.StopGracePeriod = "1h" },
		"deadline":  func(j *vibedv1.VibedJob) { j.Spec.ActiveDeadline = "soon" },
		"label key": func(j *vibedv1.VibedJob) { j.Labels["bad key!"] = "x" },
	} {
		t.Run(name, func(t *testing.T) {
			r := newJobReconciler(t, newJob(mut))
			job, _ := reconcileJob(t, r, "cell-1")
			if job.Status.Phase != vibedv1.JobFailed || job.Status.Reason != vibedv1.JobReasonInvalid {
				t.Fatalf("status %+v", job.Status)
			}
			if err := r.Get(context.Background(), types.NamespacedName{Namespace: "vibed-apps", Name: "cell-1"}, &corev1.Pod{}); !apierrors.IsNotFound(err) {
				t.Fatal("an invalid job created a Pod")
			}
		})
	}
}

func TestReservedLabel(t *testing.T) {
	for key, want := range map[string]bool{
		"vibed.dev/owner": true, "agents.x-k8s.io/x": true, "kubernetes.io/os": true,
		"app.kubernetes.io/name": true, "hived.dev/run": false, "team": false,
	} {
		if got := vibedv1.ReservedLabel(key); got != want {
			t.Errorf("ReservedLabel(%q) = %v", key, got)
		}
	}
	if !strings.HasPrefix(vibedv1.LabelJob, "vibed.dev/") {
		t.Fatal("the job label must be reserved")
	}
}

func TestSecretEnvIsReferencedFromTheJobsSecret(t *testing.T) {
	r := newJobReconciler(t, newJob(func(j *vibedv1.VibedJob) { j.Spec.SecretEnv = []string{"TOKEN"} }))
	reconcileJob(t, r, "cell-1")
	env := jobPodOf(t, r, "cell-1").Spec.Containers[0].Env
	if len(env) != 2 || env[1].Name != "TOKEN" || env[1].Value != "" || env[1].ValueFrom == nil {
		t.Fatalf("env %+v", env)
	}
	if ref := env[1].ValueFrom.SecretKeyRef; ref == nil || ref.Name != "vjob-job-uid" || ref.Key != "TOKEN" {
		t.Fatalf("ref %+v", ref)
	}
}

func TestAMissingSecretIsWaitedForThenFailsTheJob(t *testing.T) {
	waiting := func(message string) corev1.PodStatus {
		return corev1.PodStatus{Phase: corev1.PodPending, ContainerStatuses: []corev1.ContainerStatus{{
			Name:  vibedv1.JobContainerName,
			State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CreateContainerConfigError", Message: message}},
		}}}
	}
	setup := func(t *testing.T, message string) *JobReconciler {
		r := newJobReconciler(t, newJob(func(j *vibedv1.VibedJob) { j.Spec.SecretEnv = []string{"TOKEN"} }))
		reconcileJob(t, r, "cell-1")
		pod := jobPodOf(t, r, "cell-1")
		pod.CreationTimestamp = metav1.NewTime(jobClock)
		if err := r.Update(context.Background(), pod); err != nil {
			t.Fatal(err)
		}
		setPodStatus(t, r, "cell-1", waiting(message))
		return r
	}
	podGone := func(r *JobReconciler) bool {
		return apierrors.IsNotFound(r.Get(context.Background(), types.NamespacedName{Namespace: "vibed-apps", Name: "cell-1"}, &corev1.Pod{}))
	}

	r := setup(t, `secret "vjob-job-uid" not found`)
	job, res := reconcileJob(t, r, "cell-1")
	if job.Status.Phase != vibedv1.JobPending || job.Status.Reason != vibedv1.JobReasonSecretMissing || res.RequeueAfter <= 0 || podGone(r) {
		t.Fatalf("at first: %+v %+v", job.Status, res)
	}
	r.Now = func() time.Time { return jobClock.Add(jobSecretWait) }
	job, _ = reconcileJob(t, r, "cell-1")
	if job.Status.Phase != vibedv1.JobFailed || job.Status.Reason != vibedv1.JobReasonSecretMissing || !podGone(r) {
		t.Fatalf("after the wait: %+v", job.Status)
	}

	// Another config error is still permanent at once.
	r = setup(t, "image will run as root")
	job, _ = reconcileJob(t, r, "cell-1")
	if job.Status.Phase != vibedv1.JobFailed || job.Status.Reason != vibedv1.JobReasonInvalid {
		t.Fatalf("root image: %+v", job.Status)
	}
}

func TestAForbiddenPodIsRetried(t *testing.T) {
	r := newJobReconciler(t, newJob())
	working := r.Client
	r.Client = interceptor.NewClient(working.(client.WithWatch), interceptor.Funcs{
		Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
			return apierrors.NewForbidden(corev1.Resource("pods"), "cell-1", errors.New("exceeded quota"))
		},
	})
	job, res := reconcileJob(t, r, "cell-1")
	if job.Status.Phase != vibedv1.JobPending || job.Status.Reason != vibedv1.JobReasonPodRefused || res.RequeueAfter <= 0 {
		t.Fatalf("refused: %+v %+v", job.Status, res)
	}
	r.Client = working
	if job, _ = reconcileJob(t, r, "cell-1"); job.Status.PodName != "cell-1" || job.Status.Reason != "" {
		t.Fatalf("retried: %+v", job.Status)
	}
}

const keeperRef = "hived/hived-keeper:8080"

func keeperService(mut ...func(*corev1.Service)) *corev1.Service {
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "hived-keeper", Namespace: "hived"},
		Spec: corev1.ServiceSpec{
			Selector: map[string]string{"app": "keeper"},
			Ports: []corev1.ServicePort{
				{Name: "api", Port: 8080, TargetPort: intstr.FromInt32(9090)},
				{Name: "admin", Port: 9999, TargetPort: intstr.FromInt32(9999)},
			},
		},
	}
	for _, m := range mut {
		m(svc)
	}
	return svc
}

func egressReconciler(t *testing.T, objs ...client.Object) *JobReconciler {
	job := newJob(func(j *vibedv1.VibedJob) { j.Spec.Egress.AllowedServices = []string{keeperRef} })
	r := newJobReconciler(t, append(objs, job)...)
	r.NetworkPolicies = true
	r.AllowedServices = []string{keeperRef}
	return r
}

func TestAllowedServicesGetANetworkPolicy(t *testing.T) {
	r := egressReconciler(t, keeperService())
	reconcileJob(t, r, "cell-1")
	jobPodOf(t, r, "cell-1")
	np := &networkingv1.NetworkPolicy{}
	if err := r.Get(context.Background(), types.NamespacedName{Namespace: "vibed-apps", Name: "vjob-job-uid"}, np); err != nil {
		t.Fatal(err)
	}
	if len(np.OwnerReferences) != 1 || np.OwnerReferences[0].Name != "cell-1" || np.Spec.PodSelector.MatchLabels[vibedv1.LabelJob] != "cell-1" {
		t.Fatalf("policy %+v", np)
	}
	if len(np.Spec.PolicyTypes) != 1 || np.Spec.PolicyTypes[0] != networkingv1.PolicyTypeEgress || len(np.Spec.Egress) != 1 {
		t.Fatalf("spec %+v", np.Spec)
	}
	rule := np.Spec.Egress[0]
	if len(rule.Ports) != 1 || rule.Ports[0].Port.IntValue() != 9090 || len(rule.To) != 1 ||
		rule.To[0].PodSelector.MatchLabels["app"] != "keeper" || rule.To[0].NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != "hived" {
		t.Fatalf("rule %+v", rule)
	}
}

func TestAServiceThatCannotBeOpenedKeepsTheJobPending(t *testing.T) {
	for name, objs := range map[string][]client.Object{
		"missing":     nil,
		"no selector": {keeperService(func(s *corev1.Service) { s.Spec.Selector = nil })},
		"no port":     {keeperService(func(s *corev1.Service) { s.Spec.Ports = s.Spec.Ports[1:] })},
		"external":    {keeperService(func(s *corev1.Service) { s.Spec.Type = corev1.ServiceTypeExternalName })},
	} {
		t.Run(name, func(t *testing.T) {
			r := egressReconciler(t, objs...)
			job, res := reconcileJob(t, r, "cell-1")
			if job.Status.Phase != vibedv1.JobPending || job.Status.Reason != vibedv1.JobReasonServiceMissing || res.RequeueAfter <= 0 || job.Status.PodName != "" {
				t.Fatalf("status %+v %+v", job.Status, res)
			}
		})
	}
}

func TestTheControllerChecksAllowedServicesToo(t *testing.T) {
	r := egressReconciler(t, keeperService())
	r.AllowedServices = nil
	if job, _ := reconcileJob(t, r, "cell-1"); job.Status.Phase != vibedv1.JobFailed || job.Status.Reason != vibedv1.JobReasonInvalid {
		t.Fatalf("status %+v", job.Status)
	}
}

func TestNoJobPolicyWithoutNetworkPolicies(t *testing.T) {
	r := egressReconciler(t)
	r.NetworkPolicies = false
	reconcileJob(t, r, "cell-1")
	jobPodOf(t, r, "cell-1")
	var list networkingv1.NetworkPolicyList
	if err := r.List(context.Background(), &list); err != nil || len(list.Items) != 0 {
		t.Fatalf("%d policies, %v", len(list.Items), err)
	}
}

func TestProxyEnvAndPodIP(t *testing.T) {
	r := egressReconciler(t, keeperService())
	r.HTTPProxy = "http://proxy:3128"
	job := &vibedv1.VibedJob{}
	key := types.NamespacedName{Namespace: "vibed-apps", Name: "cell-1"}
	if err := r.Get(context.Background(), key, job); err != nil {
		t.Fatal(err)
	}
	job.Spec.Env = append(job.Spec.Env, vibedv1.EnvVar{Name: "HTTP_PROXY", Value: "http://mine"})
	if err := r.Update(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	reconcileJob(t, r, "cell-1")
	env := map[string][]string{}
	for _, e := range jobPodOf(t, r, "cell-1").Spec.Containers[0].Env {
		env[e.Name] = append(env[e.Name], e.Value)
	}
	if len(env["HTTP_PROXY"]) != 1 || env["HTTP_PROXY"][0] != "http://mine" || env["HTTPS_PROXY"][0] != "http://proxy:3128" {
		t.Fatalf("env %v", env)
	}
	if !strings.Contains(env["no_proxy"][0], "hived-keeper.hived.svc.cluster.local") {
		t.Fatalf("no_proxy %v", env["no_proxy"])
	}
	setPodStatus(t, r, "cell-1", corev1.PodStatus{Phase: corev1.PodPending, PodIP: "10.0.0.5"})
	if got, _ := reconcileJob(t, r, "cell-1"); got.Status.PodIP != "10.0.0.5" {
		t.Fatalf("status %+v", got.Status)
	}
}
