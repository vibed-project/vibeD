package workerd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"net/http"
	"time"

	"github.com/vibed-project/vibeD/internal/sandboxauth"
)

// Client talks to the workerd loader sidecars from vibed-controller. The
// loader runs as a StatefulSet of Replicas pods; each app is pinned to one
// replica by hash(app_id) % Replicas (refactor.md §5.6), so the same app
// always lands on the same pod and its isolate is reused across redeploys.
type Client struct {
	// Replicas is the workerd StatefulSet size.
	Replicas int
	// ControlPort is the loader's control-API port on each replica.
	ControlPort int
	// ReplicaHost returns the in-cluster DNS name (no port) of replica idx,
	// e.g. "vibed-workerd-2.vibed-workerd.vibed-system.svc.cluster.local".
	ReplicaHost func(idx int) string

	Token string
	// Creds, when set, supplies a per-call bearer for replica idx and the
	// action (sandboxauth.ActDeploy/ActRemove) instead of the shared Token.
	Creds func(idx int, act string) (string, error)
	HTTP  *http.Client
}

// Target is where a deployed worker is reachable: the replica host and the
// socket port the loader assigned. vibed-router proxies the app's hostname
// here.
type Target struct {
	Host string
	Port int
}

// Addr renders the target as host:port.
func (t Target) Addr() string { return fmt.Sprintf("%s:%d", t.Host, t.Port) }

func (c *Client) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}

// shard returns the replica index an app id is pinned to.
func (c *Client) shard(appID string) int {
	if c.Replicas <= 1 {
		return 0
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(appID))
	return int(h.Sum32() % uint32(c.Replicas))
}

// Deploy pushes the app's source to its replica's loader and returns the
// reachable Target.
func (c *Client) Deploy(ctx context.Context, appID, sourceURL, entrypoint string) (Target, error) {
	idx := c.shard(appID)
	host := c.ReplicaHost(idx)
	base := fmt.Sprintf("http://%s:%d", host, c.ControlPort)

	body, _ := json.Marshal(DeployRequest{AppID: appID, SourceURL: sourceURL, Entrypoint: entrypoint})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/deploy", bytes.NewReader(body))
	if err != nil {
		return Target{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if err := c.setAuth(req, idx, sandboxauth.ActDeploy); err != nil {
		return Target{}, err
	}

	resp, err := c.client().Do(req)
	if err != nil {
		return Target{}, fmt.Errorf("workerd deploy (replica %d): %w", idx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return Target{}, fmt.Errorf("workerd deploy (replica %d): status %d: %s", idx, resp.StatusCode, msg)
	}
	var dr DeployResponse
	if err := json.NewDecoder(resp.Body).Decode(&dr); err != nil {
		return Target{}, fmt.Errorf("workerd deploy decode: %w", err)
	}
	return Target{Host: host, Port: dr.Port}, nil
}

// Remove deletes the app from its replica's loader. A 404 is success.
func (c *Client) Remove(ctx context.Context, appID string) error {
	return c.removeAt(ctx, c.shard(appID), appID)
}

// RemoveFrom deletes the app from the replica at host, but only when that is
// a current replica the app no longer shards to: the copy left behind after
// the replica count changed and the app was redeployed on its new shard. A
// host that is the app's own shard is never touched (that is the live
// worker), and a host that is not a current replica (its pod was scaled away
// together with its scripts) needs nothing, so both return nil.
func (c *Client) RemoveFrom(ctx context.Context, appID, host string) error {
	own := c.shard(appID)
	for idx := 0; idx < c.Replicas; idx++ {
		if idx != own && c.ReplicaHost(idx) == host {
			return c.removeAt(ctx, idx, appID)
		}
	}
	return nil
}

func (c *Client) removeAt(ctx context.Context, idx int, appID string) error {
	base := fmt.Sprintf("http://%s:%d", c.ReplicaHost(idx), c.ControlPort)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, base+"/apps/"+appID, nil)
	if err != nil {
		return err
	}
	if err := c.setAuth(req, idx, sandboxauth.ActRemove); err != nil {
		return err
	}
	resp, err := c.client().Do(req)
	if err != nil {
		return fmt.Errorf("workerd remove (replica %d): %w", idx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode/100 == 2 {
		return nil
	}
	return fmt.Errorf("workerd remove (replica %d): status %d", idx, resp.StatusCode)
}

// Status reports whether appID is currently loaded on its replica and, if
// so, where it is reachable. loaded=false (with a nil error) means the loader
// answered and doesn't have the app — e.g. its pod was replaced and the
// shared scripts volume started empty — so the caller should redeploy it.
func (c *Client) Status(ctx context.Context, appID string) (target Target, loaded bool, err error) {
	idx := c.shard(appID)
	host := c.ReplicaHost(idx)
	base := fmt.Sprintf("http://%s:%d", host, c.ControlPort)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/apps/"+appID, nil)
	if err != nil {
		return Target{}, false, err
	}
	if err := c.setAuth(req, idx, sandboxauth.ActStatus); err != nil {
		return Target{}, false, err
	}
	resp, err := c.client().Do(req)
	if err != nil {
		return Target{}, false, fmt.Errorf("workerd status (replica %d): %w", idx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return Target{}, false, nil
	}
	if resp.StatusCode/100 != 2 {
		return Target{}, false, fmt.Errorf("workerd status (replica %d): status %d", idx, resp.StatusCode)
	}
	var st AppStatus
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		return Target{}, false, fmt.Errorf("workerd status decode: %w", err)
	}
	return Target{Host: host, Port: st.Port}, true, nil
}

func (c *Client) setAuth(req *http.Request, idx int, act string) error {
	if c.Creds != nil {
		tok, err := c.Creds(idx, act)
		if err != nil {
			return fmt.Errorf("workerd credentials (replica %d): %w", idx, err)
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		return nil
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	return nil
}
