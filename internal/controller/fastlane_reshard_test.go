package controller

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vibed-project/vibeD/internal/workerd"
)

// fakeLoaders answers the workerd loader control API for every replica host
// in process, tracking which apps each replica has loaded.
type fakeLoaders struct {
	mu   sync.Mutex
	apps map[string]map[string]bool // host -> app ids
}

func (f *fakeLoaders) has(host, app string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.apps[host][app]
}

func (f *fakeLoaders) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	host := r.URL.Hostname()
	if f.apps[host] == nil {
		f.apps[host] = map[string]bool{}
	}
	reply := func(code int, body any) (*http.Response, error) {
		b, _ := json.Marshal(body)
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(string(b))), Request: r}, nil
	}
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/deploy":
		var req workerd.DeployRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.apps[host][req.AppID] = true
		return reply(http.StatusOK, workerd.DeployResponse{Port: 9100})
	case strings.HasPrefix(r.URL.Path, "/apps/"):
		id := strings.TrimPrefix(r.URL.Path, "/apps/")
		if r.Method == http.MethodDelete {
			delete(f.apps[host], id)
			return reply(http.StatusOK, nil)
		}
		if !f.apps[host][id] {
			return reply(http.StatusNotFound, nil)
		}
		return reply(http.StatusOK, workerd.AppStatus{Port: 9100})
	}
	return reply(http.StatusNotFound, nil)
}

func loaderClient(replicas int, rt http.RoundTripper) *workerd.Client {
	return &workerd.Client{
		Replicas:    replicas,
		ControlPort: 9200,
		ReplicaHost: func(idx int) string { return fmt.Sprintf("vibed-workerd-%d", idx) },
		HTTP:        &http.Client{Transport: rt},
	}
}

// End to end through the real workerd client: an app deployed with one
// replica is redeployed on its new shard after the controller is restarted
// with three replicas, and the copy on replica 0 is removed afterwards.
func TestFastLaneReshardRemovesWorkerFromFormerReplica(t *testing.T) {
	loaders := &fakeLoaders{apps: map[string]map[string]bool{}}

	// Pick an app name that shards away from replica 0 under three replicas.
	probe := loaderClient(3, &fakeLoaders{apps: map[string]map[string]bool{}})
	var name, newHost string
	for i := 0; newHost == "" || newHost == "vibed-workerd-0"; i++ {
		name = fmt.Sprintf("worker-%d", i)
		tgt, err := probe.Deploy(t.Context(), name, "", "")
		if err != nil {
			t.Fatalf("probe deploy: %v", err)
		}
		newHost = tgt.Host
	}

	// Deployed while the StatefulSet had one replica.
	old := WorkerdFastLane{Client: loaderClient(1, loaders)}
	app := workerdApp(name)
	oldTarget, err := old.Deploy(t.Context(), app)
	if err != nil {
		t.Fatalf("initial deploy: %v", err)
	}
	app = readyWorkerdApp(name, oldTarget)

	// The controller now runs with three replicas.
	r := newReconciler(t, app, func(r *Reconciler) {
		r.FastLane = WorkerdFastLane{Client: loaderClient(3, loaders)}
		r.FastLaneResync = time.Nanosecond
	})

	got, _ := runOnce(t, r, app)
	if want := newHost + ":9100"; got.Status.RouteTarget != want {
		t.Fatalf("RouteTarget = %q, want %q", got.Status.RouteTarget, want)
	}
	if !loaders.has("vibed-workerd-0", name) {
		t.Fatal("former replica unloaded in the redeploying pass, before the route moved")
	}

	got, _ = runOnce(t, r, app)
	if loaders.has("vibed-workerd-0", name) {
		t.Error("stale worker still loaded on the former replica")
	}
	if !loaders.has(newHost, name) || got.Status.RouteTarget != newHost+":9100" {
		t.Errorf("app must still be served on its new replica %s (RouteTarget %q)", newHost, got.Status.RouteTarget)
	}
}
