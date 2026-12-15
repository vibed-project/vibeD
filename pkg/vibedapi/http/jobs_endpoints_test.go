package vibedhttp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	vibedauth "github.com/vibed-project/vibeD/internal/auth"
	"github.com/vibed-project/vibeD/internal/config"
	"github.com/vibed-project/vibeD/internal/jobs"
	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

func newJobsRouter(t *testing.T, enabled bool) (http.Handler, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := vibedv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&vibedv1.VibedJob{}).Build()
	srv := New(nil, nil, nil, nil)
	if enabled {
		cfg := config.Default().Jobs
		cfg.Enabled = true
		cfg.AllowedImages = []string{"ghcr.io/vibed-project/"}
		cfg.RuntimeClass = "kata-qemu"
		cfg.AllowedServices = []string{"hived/hived-keeper:8080"}
		cfg.Egress = config.JobEgressAllowlist
		svc, err := jobs.New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		svc.Client = c
		svc.Namespace = "vibed-apps"
		srv.Jobs = svc
	}
	mux := http.NewServeMux()
	HandlerFromMux(srv, mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if owner := r.Header.Get("X-Test-Owner"); owner != "" {
			r = r.WithContext(vibedauth.WithUserID(r.Context(), owner))
		}
		mux.ServeHTTP(w, r)
	}), c
}

func call(t *testing.T, h http.Handler, method, path, owner, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if owner != "" {
		req.Header.Set("X-Test-Owner", owner)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

const createBody = `{"name":"cell-1","image":"ghcr.io/vibed-project/hived-drone@sha256:abc",` +
	`"args":["run"],"env":[{"name":"HIVED_RUN","value":"r1"}],"labels":{"hived.dev/run":"r1"}}`

func decodeJob(t *testing.T, rec *httptest.ResponseRecorder) Job {
	t.Helper()
	var j Job
	if err := json.Unmarshal(rec.Body.Bytes(), &j); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return j
}

func TestJobsAreOffByDefault(t *testing.T) {
	h, _ := newJobsRouter(t, false)
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/v1/jobs"}, {http.MethodGet, "/v1/jobs"}, {http.MethodGet, "/v1/jobs/x"},
		{http.MethodDelete, "/v1/jobs/x"}, {http.MethodPost, "/v1/jobs/x/stop"}, {http.MethodGet, "/v1/jobs/x/logs"},
	} {
		if rec := call(t, h, tc.method, tc.path, "alice", ""); rec.Code != http.StatusNotImplemented {
			t.Errorf("%s %s = %d, want 501", tc.method, tc.path, rec.Code)
		}
	}
	rec := call(t, h, http.MethodGet, "/v1/capabilities", "alice", "")
	var caps Capabilities
	_ = json.Unmarshal(rec.Body.Bytes(), &caps)
	if rec.Code != http.StatusOK || len(caps.Features) != 0 || caps.Jobs == nil || *caps.Jobs.Enabled {
		t.Fatalf("capabilities %d %s", rec.Code, rec.Body.String())
	}
}

func TestJobsNeedAUser(t *testing.T) {
	h, _ := newJobsRouter(t, true)
	if rec := call(t, h, http.MethodGet, "/v1/jobs", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("list without a user = %d", rec.Code)
	}
	if rec := call(t, h, http.MethodGet, "/v1/capabilities", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("capabilities without a user = %d", rec.Code)
	}
}

func TestJobLifecycleOverHTTP(t *testing.T) {
	h, c := newJobsRouter(t, true)

	rec := call(t, h, http.MethodPost, "/v1/jobs", "alice", createBody)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body.String())
	}
	j := decodeJob(t, rec)
	if j.JobId != "cell-1" || j.Phase != JobPhasePending || (*j.Labels)["hived.dev/run"] != "r1" {
		t.Fatalf("job %+v", j)
	}
	if _, ok := (*j.Labels)[vibedv1.LabelOwner]; ok {
		t.Fatal("system labels are not shown")
	}
	if rec := call(t, h, http.MethodPost, "/v1/jobs", "alice", createBody); rec.Code != http.StatusOK {
		t.Fatalf("create again = %d", rec.Code)
	}
	if rec := call(t, h, http.MethodPost, "/v1/jobs", "alice", strings.Replace(createBody, `"run"]`, `"other"]`, 1)); rec.Code != http.StatusConflict {
		t.Fatalf("different spec = %d", rec.Code)
	}

	// The controller reports an exit.
	job := &vibedv1.VibedJob{}
	key := types.NamespacedName{Namespace: "vibed-apps", Name: "cell-1"}
	_ = c.Get(context.Background(), key, job)
	code := int32(3)
	job.Status = vibedv1.VibedJobStatus{Phase: vibedv1.JobFailed, Reason: vibedv1.JobReasonExited, ExitCode: &code, PodName: "cell-1"}
	if err := c.Status().Update(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	j = decodeJob(t, call(t, h, http.MethodGet, "/v1/jobs/cell-1", "alice", ""))
	if j.Phase != JobPhaseFailed || j.ExitCode == nil || *j.ExitCode != 3 || *j.Reason != "Exited" {
		t.Fatalf("job %+v", j)
	}
	if rec := call(t, h, http.MethodGet, "/v1/jobs/cell-1", "bob", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("bob reads alice's job = %d", rec.Code)
	}

	if rec := call(t, h, http.MethodPost, "/v1/jobs/cell-1/stop", "alice", ""); rec.Code != http.StatusAccepted {
		t.Fatalf("stop = %d", rec.Code)
	}
	if rec := call(t, h, http.MethodDelete, "/v1/jobs/cell-1", "alice", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d", rec.Code)
	}
	if rec := call(t, h, http.MethodGet, "/v1/jobs/cell-1", "alice", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("after delete = %d", rec.Code)
	}
}

func TestCreateJobErrors(t *testing.T) {
	h, _ := newJobsRouter(t, true)
	for name, tc := range map[string]struct {
		body string
		want int
	}{
		"not JSON":       {`{`, http.StatusBadRequest},
		"unknown field":  {`{"name":"a","image":"ghcr.io/vibed-project/x","privileged":true}`, http.StatusBadRequest},
		"image refused":  {`{"name":"a","image":"docker.io/x"}`, http.StatusBadRequest},
		"reserved label": {`{"name":"a","image":"ghcr.io/vibed-project/x","labels":{"vibed.dev/owner":"bob"}}`, http.StatusBadRequest},
	} {
		if rec := call(t, h, http.MethodPost, "/v1/jobs", "alice", tc.body); rec.Code != tc.want {
			t.Errorf("%s = %d %s", name, rec.Code, rec.Body.String())
		}
	}
}

func TestListJobsBySelector(t *testing.T) {
	h, _ := newJobsRouter(t, true)
	for _, b := range []string{
		`{"name":"a","image":"ghcr.io/vibed-project/x","labels":{"hived.dev/run":"r1"}}`,
		`{"name":"b","image":"ghcr.io/vibed-project/x","labels":{"hived.dev/run":"r2"}}`,
	} {
		if rec := call(t, h, http.MethodPost, "/v1/jobs", "alice", b); rec.Code != http.StatusCreated {
			t.Fatalf("create = %d %s", rec.Code, rec.Body.String())
		}
	}
	rec := call(t, h, http.MethodGet, "/v1/jobs?selector=hived.dev/run%3Dr2", "alice", "")
	var out struct {
		Items []Job `json:"items"`
		Total int   `json:"total"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if rec.Code != http.StatusOK || out.Total != 1 || out.Items[0].JobId != "b" {
		t.Fatalf("list = %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(t, h, http.MethodGet, "/v1/jobs?selector=%3D%3D", "alice", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad selector = %d", rec.Code)
	}
}

func TestJobLogsBeforeThePodExists(t *testing.T) {
	h, _ := newJobsRouter(t, true)
	call(t, h, http.MethodPost, "/v1/jobs", "alice", createBody)
	if rec := call(t, h, http.MethodGet, "/v1/jobs/cell-1/logs", "alice", ""); rec.Code != http.StatusConflict {
		t.Fatalf("logs without a Pod = %d %s", rec.Code, rec.Body.String())
	}
}

func TestCapabilitiesWithJobs(t *testing.T) {
	h, _ := newJobsRouter(t, true)
	rec := call(t, h, http.MethodGet, "/v1/capabilities", "alice", "")
	var caps Capabilities
	_ = json.Unmarshal(rec.Body.Bytes(), &caps)
	if rec.Code != http.StatusOK || !strings.Contains(strings.Join(caps.Features, ","), "jobs.stop") ||
		!*caps.Jobs.Enabled || *caps.Jobs.Isolation != "vm" || *caps.Jobs.RuntimeClass != "kata-qemu" {
		t.Fatalf("capabilities %s", rec.Body.String())
	}
}

func TestSecretEnvIsNeverReturned(t *testing.T) {
	h, c := newJobsRouter(t, true)
	const value = "s3cr3t-token"
	body := `{"name":"cell-1","image":"ghcr.io/vibed-project/x@sha256:abc","secret_env":[{"name":"TOKEN","value":"` + value + `"}]}`
	for _, rec := range []*httptest.ResponseRecorder{
		call(t, h, http.MethodPost, "/v1/jobs", "alice", body),
		call(t, h, http.MethodPost, "/v1/jobs", "alice", body),
		call(t, h, http.MethodGet, "/v1/jobs/cell-1", "alice", ""),
		call(t, h, http.MethodGet, "/v1/jobs", "alice", ""),
	} {
		if rec.Code >= 300 || strings.Contains(rec.Body.String(), value) {
			t.Fatalf("%d %s", rec.Code, rec.Body.String())
		}
	}
	var secrets corev1.SecretList
	if err := c.List(context.Background(), &secrets); err != nil {
		t.Fatal(err)
	}
	if len(secrets.Items) != 1 || string(secrets.Items[0].Data["TOKEN"]) != value {
		t.Fatalf("secrets %d", len(secrets.Items))
	}
}

func TestJobEgressOverHTTP(t *testing.T) {
	h, c := newJobsRouter(t, true)
	rec := call(t, h, http.MethodPost, "/v1/jobs", "alice",
		`{"name":"cell-1","image":"ghcr.io/vibed-project/x@sha256:abc","egress":{"allowed_hosts":["api.example.com"],"allowed_services":["hived/hived-keeper:8080"]}}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	job := &vibedv1.VibedJob{}
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "vibed-apps", Name: "cell-1"}, job); err != nil {
		t.Fatal(err)
	}
	if len(job.Spec.Egress.AllowedHosts) != 1 || len(job.Spec.Egress.AllowedServices) != 1 {
		t.Fatalf("egress %+v", job.Spec.Egress)
	}
	rec = call(t, h, http.MethodPost, "/v1/jobs", "alice",
		`{"name":"cell-2","image":"ghcr.io/vibed-project/x@sha256:abc","egress":{"allowed_services":["default/kubernetes:443"]}}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("service not allowed: %d", rec.Code)
	}
	if rec = call(t, h, http.MethodGet, "/v1/capabilities", "alice", ""); !strings.Contains(rec.Body.String(), `"egress":"allowlist"`) {
		t.Fatalf("capabilities %s", rec.Body.String())
	}
}
