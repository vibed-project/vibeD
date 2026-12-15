package vibedhttp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"k8s.io/apimachinery/pkg/labels"

	vibedauth "github.com/vibed-project/vibeD/internal/auth"
	"github.com/vibed-project/vibeD/internal/config"
	"github.com/vibed-project/vibeD/internal/jobs"
	"github.com/vibed-project/vibeD/internal/version"
	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// maxJobBody caps a create request: a job's spec is small, and anything
// large is a mistake or an attack.
const maxJobBody = 1 << 20

// jobCaller returns the authenticated caller, or writes the error response
// and returns "" when there is none or jobs are off.
func (s *Server) jobCaller(w http.ResponseWriter, r *http.Request, op string) string {
	if s.Jobs == nil {
		notImplemented(w, op, "jobs are not enabled on this installation (jobs.enabled)")
		return ""
	}
	owner := vibedauth.UserIDFromContext(r.Context())
	if owner == "" {
		writeJSON(w, http.StatusUnauthorized, Error{Code: "unauthenticated", Message: "no authenticated user"})
	}
	return owner
}

// writeJobError maps a jobs.Service error to its response.
func writeJobError(w http.ResponseWriter, op string, err error) {
	switch {
	case errors.Is(err, jobs.ErrNotFound):
		writeJSON(w, http.StatusNotFound, Error{Code: "not_found", Message: "job not found"})
	case errors.Is(err, jobs.ErrInvalid):
		writeJSON(w, http.StatusBadRequest, Error{Code: "invalid_job", Message: err.Error()})
	case errors.Is(err, jobs.ErrConflict):
		writeJSON(w, http.StatusConflict, Error{Code: "conflict", Message: err.Error()})
	case errors.Is(err, jobs.ErrQuota):
		writeJSON(w, http.StatusTooManyRequests, Error{Code: "quota_exceeded", Message: err.Error()})
	case errors.Is(err, jobs.ErrNoPod):
		writeJSON(w, http.StatusConflict, Error{Code: "no_pod", Message: err.Error()})
	case forbidden(err):
		writeJSON(w, http.StatusForbidden, Error{Code: "forbidden", Message: err.Error()})
	default:
		writeJSON(w, http.StatusInternalServerError, Error{Code: op + "_failed", Message: err.Error()})
	}
}

func (s *Server) CreateJob(w http.ResponseWriter, r *http.Request) {
	owner := s.jobCaller(w, r, "create_job")
	if owner == "" {
		return
	}
	var body JobCreate
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxJobBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, Error{Code: "invalid_job", Message: "invalid JSON body: " + err.Error()})
		return
	}
	req := jobs.CreateRequest{Name: body.Name, Image: body.Image}
	if body.Command != nil {
		req.Command = *body.Command
	}
	if body.Args != nil {
		req.Args = *body.Args
	}
	if body.Env != nil {
		for _, e := range *body.Env {
			v := ""
			if e.Value != nil {
				v = *e.Value
			}
			req.Env = append(req.Env, vibedv1.EnvVar{Name: e.Name, Value: v})
		}
	}
	if body.SecretEnv != nil {
		for _, e := range *body.SecretEnv {
			v := ""
			if e.Value != nil {
				v = *e.Value
			}
			req.SecretEnv = append(req.SecretEnv, vibedv1.EnvVar{Name: e.Name, Value: v})
		}
	}
	if body.Egress != nil {
		if body.Egress.AllowedHosts != nil {
			req.Egress.AllowedHosts = *body.Egress.AllowedHosts
		}
		if body.Egress.AllowedServices != nil {
			req.Egress.AllowedServices = *body.Egress.AllowedServices
		}
	}
	if body.Labels != nil {
		req.Labels = *body.Labels
	}
	if body.Resources != nil {
		if body.Resources.Cpu != nil {
			req.Resources.CPU = *body.Resources.Cpu
		}
		if body.Resources.Memory != nil {
			req.Resources.Memory = *body.Resources.Memory
		}
	}
	if body.ActiveDeadline != nil {
		req.ActiveDeadline = *body.ActiveDeadline
	}
	if body.StopGracePeriod != nil {
		req.StopGracePeriod = *body.StopGracePeriod
	}
	job, created, err := s.Jobs.Create(r.Context(), owner, req)
	if err != nil {
		writeJobError(w, "create_job", err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, toAPIJob(job))
}

func (s *Server) ListJobs(w http.ResponseWriter, r *http.Request, params ListJobsParams) {
	owner := s.jobCaller(w, r, "list_jobs")
	if owner == "" {
		return
	}
	sel := labels.Everything()
	if params.Selector != nil && *params.Selector != "" {
		var err error
		if sel, err = labels.Parse(*params.Selector); err != nil {
			writeJSON(w, http.StatusBadRequest, Error{Code: "invalid_selector", Message: err.Error()})
			return
		}
	}
	limit, offset := 0, 0
	if params.Limit != nil {
		limit = *params.Limit
	}
	if params.Offset != nil {
		offset = *params.Offset
	}
	items, total, err := s.Jobs.List(r.Context(), owner, sel, limit, offset)
	if err != nil {
		writeJobError(w, "list_jobs", err)
		return
	}
	out := make([]Job, 0, len(items))
	for i := range items {
		out = append(out, toAPIJob(&items[i]))
	}
	writeJSON(w, http.StatusOK, struct {
		Items []Job `json:"items"`
		Total int   `json:"total"`
	}{Items: out, Total: total})
}

func (s *Server) GetJob(w http.ResponseWriter, r *http.Request, jobID JobID) {
	owner := s.jobCaller(w, r, "get_job")
	if owner == "" {
		return
	}
	job, err := s.Jobs.Get(r.Context(), owner, jobID)
	if err != nil {
		writeJobError(w, "get_job", err)
		return
	}
	writeJSON(w, http.StatusOK, toAPIJob(job))
}

func (s *Server) DeleteJob(w http.ResponseWriter, r *http.Request, jobID JobID) {
	owner := s.jobCaller(w, r, "delete_job")
	if owner == "" {
		return
	}
	if err := s.Jobs.Delete(r.Context(), owner, jobID); err != nil {
		writeJobError(w, "delete_job", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) StopJob(w http.ResponseWriter, r *http.Request, jobID JobID) {
	owner := s.jobCaller(w, r, "stop_job")
	if owner == "" {
		return
	}
	job, err := s.Jobs.Stop(r.Context(), owner, jobID)
	if err != nil {
		writeJobError(w, "stop_job", err)
		return
	}
	writeJSON(w, http.StatusAccepted, toAPIJob(job))
}

func (s *Server) StreamJobLogs(w http.ResponseWriter, r *http.Request, jobID JobID, params StreamJobLogsParams) {
	owner := s.jobCaller(w, r, "stream_job_logs")
	if owner == "" {
		return
	}
	job, err := s.Jobs.Get(r.Context(), owner, jobID)
	if err != nil {
		writeJobError(w, "stream_job_logs", err)
		return
	}
	if job.Status.PodName == "" {
		writeJobError(w, "stream_job_logs", jobs.ErrNoPod)
		return
	}
	if !s.acquireLogStream(owner) {
		w.Header().Set("Retry-After", "5")
		writeJSON(w, http.StatusTooManyRequests, Error{
			Code:    "too_many_log_streams",
			Message: fmt.Sprintf("too many concurrent log streams (per-user limit %d, or global capacity reached)", s.perUserLogStreamLimit()),
		})
		return
	}
	defer s.releaseLogStream(owner)
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, Error{Code: "no_streaming", Message: "response writer does not support streaming"})
		return
	}
	follow := params.Follow != nil && *params.Follow
	started := false
	err = s.Jobs.Logs(r.Context(), owner, jobID, follow, func(line string) error {
		if !started {
			startSSE(w, flusher)
			started = true
		}
		if _, werr := fmt.Fprintf(w, "data: %s\n\n", line); werr != nil {
			return werr
		}
		flusher.Flush()
		return nil
	})
	if !started {
		// Nothing was written yet, so a plain error response is still possible.
		if err != nil && !errors.Is(err, context.Canceled) {
			writeJobError(w, "stream_job_logs", err)
			return
		}
		startSSE(w, flusher)
		return
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintf(w, "event: error\ndata: %s\n\n", strings.ReplaceAll(err.Error(), "\n", " "))
		flusher.Flush()
	}
}

func startSSE(w http.ResponseWriter, flusher http.Flusher) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()
}

// GetCapabilities reports the optional features this installation serves.
func (s *Server) GetCapabilities(w http.ResponseWriter, r *http.Request) {
	if vibedauth.UserIDFromContext(r.Context()) == "" {
		writeJSON(w, http.StatusUnauthorized, Error{Code: "unauthenticated", Message: "no authenticated user"})
		return
	}
	out := Capabilities{Version: version.Version, Features: []string{}}
	enabled := s.Jobs != nil
	jc := struct {
		Egress            *CapabilitiesJobsEgress    `json:"egress,omitempty"`
		Enabled           *bool                      `json:"enabled,omitempty"`
		Isolation         *CapabilitiesJobsIsolation `json:"isolation,omitempty"`
		MaxActiveDeadline *string                    `json:"max_active_deadline,omitempty"`
		RequireDigest     *bool                      `json:"require_digest,omitempty"`
		RuntimeClass      *string                    `json:"runtime_class,omitempty"`
	}{Enabled: &enabled}
	if enabled {
		out.Features = append(out.Features, "jobs", "jobs.egress", "jobs.exit-code", "jobs.labels", "jobs.logs-after-exit", "jobs.secret-env", "jobs.stop")
		cfg := s.Jobs.Config()
		iso := CapabilitiesJobsIsolation("none")
		if cfg.RuntimeClass != "" {
			iso = "vm"
			rc := cfg.RuntimeClass
			jc.RuntimeClass = &rc
		}
		jc.Isolation = &iso
		egress := CapabilitiesJobsEgress(config.JobEgressOpen)
		if cfg.Egress != "" {
			egress = CapabilitiesJobsEgress(cfg.Egress)
		}
		jc.Egress = &egress
		rd := cfg.RequireDigest
		jc.RequireDigest = &rd
		if cfg.MaxActiveDeadline > 0 {
			d := cfg.MaxActiveDeadline.String()
			jc.MaxActiveDeadline = &d
		}
	}
	out.Jobs = &jc
	writeJSON(w, http.StatusOK, out)
}

// toAPIJob maps a VibedJob to the API's Job shape.
func toAPIJob(job *vibedv1.VibedJob) Job {
	st := job.Status
	phase := JobPhase(st.Phase)
	if phase == "" {
		phase = JobPhasePending
	}
	out := Job{JobId: job.Name, Image: job.Spec.Image, Phase: phase}
	if job.Spec.Owner != "" {
		out.Owner = strPtr(job.Spec.Owner)
	}
	client := map[string]string{}
	for k, v := range job.Labels {
		if !vibedv1.ReservedLabel(k) {
			client[k] = v
		}
	}
	if len(client) > 0 {
		out.Labels = &client
	}
	if st.Reason != "" {
		out.Reason = strPtr(st.Reason)
	}
	if st.Message != "" {
		out.Message = strPtr(st.Message)
	}
	if st.ExitCode != nil {
		code := int(*st.ExitCode)
		out.ExitCode = &code
	}
	if st.OOMKilled {
		t := true
		out.OomKilled = &t
	}
	if job.Spec.Stop {
		t := true
		out.StopRequested = &t
	}
	if st.Stopped {
		t := true
		out.Stopped = &t
	}
	if !job.CreationTimestamp.IsZero() {
		t := job.CreationTimestamp.Time
		out.CreatedAt = &t
	}
	if st.StartedAt != nil {
		t := st.StartedAt.Time
		out.StartedAt = &t
	}
	if st.FinishedAt != nil {
		t := st.FinishedAt.Time
		out.FinishedAt = &t
	}
	return out
}
