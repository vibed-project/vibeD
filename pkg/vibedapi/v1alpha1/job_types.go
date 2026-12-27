package v1alpha1

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// VibedJob runs one prebuilt container image to completion, once, in an
// isolated Pod (docs/docs/adr/ADR-0002-run-to-completion-jobs.md). Unlike a
// VibedApp it has no source, no route and no warm pool: it is started, it
// exits, and its exit code and logs stay readable until it is deleted.

// JobPhase is the coarse lifecycle of a VibedJob.
//
// +kubebuilder:validation:Enum=Pending;Running;Succeeded;Failed
type JobPhase string

const (
	// JobPending: the Pod does not exist yet or has not started its container.
	JobPending JobPhase = "Pending"
	// JobRunning: the container is running.
	JobRunning JobPhase = "Running"
	// JobSucceeded: the container exited with code 0.
	JobSucceeded JobPhase = "Succeeded"
	// JobFailed: the container exited with another code, was killed, was
	// stopped, or the job could not be started. Reason says which.
	JobFailed JobPhase = "Failed"
)

// Reasons a VibedJob reports in status.reason.
const (
	JobReasonExited        = "Exited"
	JobReasonOOMKilled     = "OOMKilled"
	JobReasonStopped       = "Stopped"
	JobReasonDeadline      = "DeadlineExceeded"
	JobReasonInvalid       = "Invalid"
	JobReasonPodFailed     = "PodFailed"
	JobReasonPodLost       = "PodLost"
	JobReasonPodRefused    = "PodRefused"
	JobReasonImagePull     = "ImagePullFailed"
	JobReasonUnschedulable = "Unschedulable"
	// JobReasonSecretMissing: the Secret with the values of spec.secretEnv
	// does not exist, or lacks one of them.
	JobReasonSecretMissing = "SecretMissing"
	// JobReasonServiceMissing: a Service in spec.egress.allowedServices does
	// not exist, lacks the port, or selects no Pods.
	JobReasonServiceMissing = "ServiceMissing"
)

// JobEgress is what a job may reach beyond cluster DNS. What applies without
// it is the operator's network posture (see /v1/capabilities, jobs.egress).
type JobEgress struct {
	// AllowedHosts are external hostnames the job may reach over HTTP(S)
	// through the egress proxy, exact or as "*.example.com". They limit the
	// job only with egress control on.
	//
	// +kubebuilder:validation:MaxItems=64
	AllowedHosts []string `json:"allowedHosts,omitempty"`
	// AllowedServices are in-cluster Services the job may connect to directly,
	// each as "namespace/service:port". The operator limits which may be named
	// (jobs.allowedServices).
	//
	// +kubebuilder:validation:MaxItems=16
	AllowedServices []string `json:"allowedServices,omitempty"`
}

// JobServiceRef is a parsed entry of JobEgress.AllowedServices.
type JobServiceRef struct {
	Namespace string
	Name      string
	Port      int32
}

var jobServiceRef = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)/([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?):([1-9][0-9]{0,4})$`)

// ParseJobServiceRef parses "namespace/service:port".
func ParseJobServiceRef(s string) (JobServiceRef, error) {
	m := jobServiceRef.FindStringSubmatch(s)
	if m == nil {
		return JobServiceRef{}, fmt.Errorf("service %q: want namespace/service:port", s)
	}
	port, err := strconv.Atoi(m[5])
	if err != nil || port > 65535 {
		return JobServiceRef{}, fmt.Errorf("service %q: port out of range", s)
	}
	return JobServiceRef{Namespace: m[1], Name: m[3], Port: int32(port)}, nil
}

// JobSecretName names the Secret that holds the values of a job's secretEnv.
// It comes from the job's UID, so a Secret left by an earlier job of the same
// name is never used.
func JobSecretName(job *VibedJob) string { return "vjob-" + string(job.UID) }

// JobContainerName is the name of the one container in a job's Pod.
const JobContainerName = "job"

// MaxJobStopGrace is the longest spec.stopGracePeriod may be.
const MaxJobStopGrace = 5 * time.Minute

// reservedLabelPrefixes are label key prefixes a client may not set on a job.
var reservedLabelPrefixes = []string{"vibed.dev/", "agents.x-k8s.io/", "kubernetes.io/", "k8s.io/"}

// ReservedLabel reports whether key is a label only vibeD or Kubernetes may
// set, such as vibed.dev/owner or app.kubernetes.io/name.
func ReservedLabel(key string) bool {
	for _, p := range reservedLabelPrefixes {
		if strings.HasPrefix(key, p) || strings.Contains(key, "."+p) {
			return true
		}
	}
	return false
}

// LabelJob is set on every Pod the controller creates for a VibedJob, with
// the job's name as its value. The job NetworkPolicy and the controller's
// Pod cache select on it.
const LabelJob = "vibed.dev/job"

// Labels of a job created with a hiveD Keeper token, from the token's
// claims. Clients can't set them (reserved prefix), so they say which hive,
// Colony, Run and attempt created the job.
const (
	LabelHivedHive    = "vibed.dev/hived-hive"
	LabelHivedColony  = "vibed.dev/hived-colony"
	LabelHivedRun     = "vibed.dev/hived-run"
	LabelHivedAttempt = "vibed.dev/hived-attempt"
)

// JobResources sets the CPU and memory of a job's container. Requests equal
// limits. Strings use Kubernetes quantity syntax ("500m", "256Mi").
type JobResources struct {
	CPU    string `json:"cpu,omitempty"`
	Memory string `json:"memory,omitempty"`
}

// VibedJobSpec is the desired state of a VibedJob. Everything but Stop is
// fixed once the job exists.
type VibedJobSpec struct {
	// Owner is the authenticated identity that created the job.
	Owner string `json:"owner"`
	// Image is the OCI image to run, by tag or digest. The operator limits
	// which images may run (jobs.allowedImages).
	//
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=512
	Image string `json:"image"`
	// Command replaces the image's entrypoint when set.
	//
	// +kubebuilder:validation:MaxItems=64
	Command []string `json:"command,omitempty"`
	// Args replaces the image's arguments when set.
	//
	// +kubebuilder:validation:MaxItems=256
	Args []string `json:"args,omitempty"`
	// Env are environment variables of the container, with literal values.
	//
	// +kubebuilder:validation:MaxItems=128
	Env []EnvVar `json:"env,omitempty"`
	// SecretEnv names the environment variables whose values are secret. The
	// spec holds only the names: the values are in a Secret the API server
	// creates for the job (JobSecretName), one key per name.
	//
	// +kubebuilder:validation:MaxItems=128
	SecretEnv []string `json:"secretEnv,omitempty"`
	// Egress is what the job may reach over the network.
	Egress JobEgress `json:"egress,omitempty"`
	// Resources limits the container. Empty fields take the operator's
	// defaults; nothing is ever unlimited.
	Resources JobResources `json:"resources,omitempty"`
	// ActiveDeadline is the longest the job may run, in Go duration syntax
	// ("30m"). Empty means the operator's maximum, if any.
	ActiveDeadline string `json:"activeDeadline,omitempty"`
	// StopGracePeriod is how long the container has between SIGTERM and
	// SIGKILL when it is stopped, in Go duration syntax. Default 10s, at most
	// 5m.
	StopGracePeriod string `json:"stopGracePeriod,omitempty"`
	// Stop asks the controller to stop the job: SIGTERM, then SIGKILL after
	// StopGracePeriod. The job and its Pod stay, with their logs and exit
	// code, until the job is deleted. It cannot be undone.
	Stop bool `json:"stop,omitempty"`
}

// VibedJobStatus is the observed state of a VibedJob.
type VibedJobStatus struct {
	Phase JobPhase `json:"phase,omitempty"`
	// Reason is a CamelCase word for why the job is in its phase.
	Reason string `json:"reason,omitempty"`
	// Message explains Reason for people.
	Message string `json:"message,omitempty"`
	// ExitCode is the container's exit code, once it has exited.
	ExitCode *int32 `json:"exitCode,omitempty"`
	// OOMKilled is true when the container was killed for exceeding its
	// memory limit.
	OOMKilled bool `json:"oomKilled,omitempty"`
	// Stopped is true once the controller has acted on spec.stop.
	Stopped bool `json:"stopped,omitempty"`
	// PodName is the Pod running the job.
	PodName string `json:"podName,omitempty"`
	// PodIP is that Pod's IP. The egress authorizer matches the source of a
	// connection to the job by it.
	PodIP string `json:"podIP,omitempty"`
	// StartedAt is when the container started.
	StartedAt *metav1.Time `json:"startedAt,omitempty"`
	// FinishedAt is when the container exited.
	FinishedAt *metav1.Time `json:"finishedAt,omitempty"`
	// ObservedGeneration is the generation this status was written for.
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// Finished reports whether the job has reached a terminal phase.
func (s VibedJobStatus) Finished() bool {
	return s.Phase == JobSucceeded || s.Phase == JobFailed
}

// VibedJob is a container image run to completion once.
//
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=vjob
// +kubebuilder:printcolumn:name=Phase,type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name=Reason,type=string,JSONPath=`.status.reason`
// +kubebuilder:printcolumn:name=Exit,type=integer,JSONPath=`.status.exitCode`
// +kubebuilder:printcolumn:name=Age,type=date,JSONPath=`.metadata.creationTimestamp`
type VibedJob struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   VibedJobSpec   `json:"spec"`
	Status VibedJobStatus `json:"status,omitempty"`
}

// VibedJobList is a list of VibedJob.
//
// +kubebuilder:object:root=true
type VibedJobList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []VibedJob `json:"items"`
}
