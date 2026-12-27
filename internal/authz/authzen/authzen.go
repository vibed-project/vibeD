// Package authzen is an authz.Authorizer that asks a central policy decision
// point through the OpenID AuthZEN Authorization API (vibeD ADR-0003, C.11).
//
// It only narrows (authz.Narrower): the built-in owner/admin checks still
// apply and the PDP is asked on top of them, so it can deny what they allow
// but never allow what they deny. It fails closed: no answer, an error or an
// answer it can't read is a denial. It decides the app.* and job.* actions;
// every other action it allows, leaving it to the built-in rule.
package authzen

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/vibed-project/vibeD/internal/authz"
	"github.com/vibed-project/vibeD/internal/config"
)

const (
	evaluationPath  = "/access/v1/evaluation"
	evaluationsPath = "/access/v1/evaluations"

	defaultTimeout   = time.Second
	defaultCacheSize = 10000
	maxResponseBytes = 1 << 20
	maxReasonBytes   = 512
)

var decisions = promauto.NewCounterVec(prometheus.CounterOpts{
	Namespace: "vibed",
	Name:      "authz_pdp_decisions_total",
	Help:      "Access decisions asked of the PDP, by action and result (allow|deny|error); cached ones included.",
}, []string{"action", "result"})

// Subject, Action and Resource are the AuthZEN entities.
type (
	Subject struct {
		Type       string         `json:"type"`
		ID         string         `json:"id"`
		Properties map[string]any `json:"properties,omitempty"`
	}
	Action struct {
		Name string `json:"name"`
	}
	Resource struct {
		Type       string         `json:"type"`
		ID         string         `json:"id"`
		Properties map[string]any `json:"properties,omitempty"`
	}
)

// Evaluation is one AuthZEN access evaluation request.
type Evaluation struct {
	Subject  Subject        `json:"subject"`
	Action   Action         `json:"action"`
	Resource Resource       `json:"resource"`
	Context  map[string]any `json:"context,omitempty"`
}

// Decision is one AuthZEN answer.
type Decision struct {
	Decision *bool          `json:"decision"`
	Context  map[string]any `json:"context,omitempty"`
}

// PDP asks the configured policy decision point.
type PDP struct {
	base    string
	token   string
	client  *http.Client
	ttl     time.Duration
	size    int
	logger  *slog.Logger
	now     func() time.Time
	mu      sync.Mutex
	cache   map[[32]byte]cached
	context map[string]any
}

type cached struct {
	allow   bool
	reason  string
	expires time.Time
}

// New returns the PDP authorizer for cfg.
func New(cfg config.PDPConfig, logger *slog.Logger) (*PDP, error) {
	if !cfg.Enabled() {
		return nil, errors.New("authz.pdp.url is empty")
	}
	if logger == nil {
		logger = slog.Default()
	}
	token, err := resolveSecret(cfg.Token)
	if err != nil {
		return nil, fmt.Errorf("authz.pdp.token: %w", err)
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	size := cfg.CacheSize
	if size <= 0 {
		size = defaultCacheSize
	}
	return &PDP{
		base:    strings.TrimRight(cfg.URL, "/"),
		token:   token,
		client:  &http.Client{Timeout: timeout},
		ttl:     cfg.CacheTTL,
		size:    size,
		logger:  logger,
		now:     time.Now,
		cache:   map[[32]byte]cached{},
		context: map[string]any{"service": "vibed"},
	}, nil
}

func resolveSecret(v string) (string, error) {
	switch {
	case strings.HasPrefix(v, "env:"):
		return os.Getenv(strings.TrimPrefix(v, "env:")), nil
	case strings.HasPrefix(v, "file:"):
		b, err := os.ReadFile(strings.TrimPrefix(v, "file:"))
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(b)), nil
	}
	return v, nil
}

// Narrows implements authz.Narrower: the built-in checks stay in force.
func (p *PDP) Narrows() bool { return true }

// decides reports whether the PDP is asked about action.
func decides(a authz.Action) bool {
	return strings.HasPrefix(string(a), "app.") || strings.HasPrefix(string(a), "job.")
}

// Evaluation maps an authz.Request to the AuthZEN request vibeD sends.
func (p *PDP) Evaluation(req authz.Request) Evaluation {
	subj := Subject{Type: "user", ID: req.Subject, Properties: map[string]any{"role": req.Role}}
	kind := req.Resource.Kind
	if kind == "" {
		kind = "app"
	}
	props := map[string]any{}
	for k, v := range map[string]string{
		"owner": req.Resource.Owner, "namespace": req.Resource.Namespace, "department": req.Resource.Department,
	} {
		if v != "" {
			props[k] = v
		}
	}
	if len(req.Resource.SharedWith) > 0 {
		props["shared_with"] = req.Resource.SharedWith
	}
	if len(props) == 0 {
		props = nil
	}
	return Evaluation{
		Subject:  subj,
		Action:   Action{Name: string(req.Action)},
		Resource: Resource{Type: kind, ID: req.Resource.ID, Properties: props},
		Context:  p.context,
	}
}

// Authorize implements authz.Authorizer.
func (p *PDP) Authorize(ctx context.Context, req authz.Request) error {
	if !decides(req.Action) {
		return nil
	}
	ev := p.Evaluation(req)
	key := cacheKey(ev)
	if c, ok := p.cached(key); ok {
		return p.result(req, c.allow, c.reason, true, nil)
	}
	var d Decision
	err := p.post(ctx, evaluationPath, ev, &d)
	if err == nil && d.Decision == nil {
		err = errors.New("the answer has no decision")
	}
	if err != nil {
		return p.result(req, false, "", false, err)
	}
	reason := reasonOf(d.Context)
	p.store(key, *d.Decision, reason)
	return p.result(req, *d.Decision, reason, false, nil)
}

// AuthorizeBatch implements authz.BatchAuthorizer with one batch evaluation
// for every request the cache can't answer.
func (p *PDP) AuthorizeBatch(ctx context.Context, reqs []authz.Request) []error {
	out := make([]error, len(reqs))
	type pending struct {
		i   int
		key [32]byte
	}
	var ask []pending
	var evs []Evaluation
	for i, req := range reqs {
		if !decides(req.Action) {
			continue
		}
		ev := p.Evaluation(req)
		key := cacheKey(ev)
		if c, ok := p.cached(key); ok {
			out[i] = p.result(req, c.allow, c.reason, true, nil)
			continue
		}
		ask = append(ask, pending{i: i, key: key})
		evs = append(evs, ev)
	}
	if len(ask) == 0 {
		return out
	}
	body := struct {
		Evaluations []Evaluation   `json:"evaluations"`
		Options     map[string]any `json:"options"`
	}{Evaluations: evs, Options: map[string]any{"evaluations_semantic": "execute_all"}}
	var resp struct {
		Evaluations []Decision `json:"evaluations"`
	}
	err := p.post(ctx, evaluationsPath, body, &resp)
	if err == nil && len(resp.Evaluations) != len(evs) {
		err = fmt.Errorf("%d decisions for %d evaluations", len(resp.Evaluations), len(evs))
	}
	for j, a := range ask {
		req := reqs[a.i]
		if err != nil {
			out[a.i] = p.result(req, false, "", false, err)
			continue
		}
		d := resp.Evaluations[j]
		if d.Decision == nil {
			out[a.i] = p.result(req, false, "", false, errors.New("the answer has no decision"))
			continue
		}
		reason := reasonOf(d.Context)
		p.store(a.key, *d.Decision, reason)
		out[a.i] = p.result(req, *d.Decision, reason, false, nil)
	}
	return out
}

// result logs the decision, counts it and turns it into the Authorize error.
// Every decision is logged, so that it can be attributed (ADR-0003, C.11).
func (p *PDP) result(req authz.Request, allow bool, reason string, fromCache bool, err error) error {
	attrs := []any{"action", string(req.Action), "subject", req.Subject, "resource", req.Resource.Kind + "/" + req.Resource.ID, "cached", fromCache}
	if err != nil {
		decisions.WithLabelValues(string(req.Action), "error").Inc()
		p.logger.Warn("PDP decision: deny, the PDP did not answer", append(attrs, "error", err.Error())...)
		return &authz.DeniedError{Action: req.Action, Reason: "the policy decision point did not answer (fail closed)"}
	}
	if allow {
		decisions.WithLabelValues(string(req.Action), "allow").Inc()
		p.logger.Info("PDP decision: allow", append(attrs, "reason", reason)...)
		return nil
	}
	decisions.WithLabelValues(string(req.Action), "deny").Inc()
	p.logger.Info("PDP decision: deny", append(attrs, "reason", reason)...)
	why := "denied by the policy decision point"
	if reason != "" {
		why += ": " + reason
	}
	return &authz.DeniedError{Action: req.Action, Reason: why}
}

func (p *PDP) post(ctx context.Context, path string, body, into any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.base+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if p.token != "" {
		req.Header.Set("Authorization", "Bearer "+p.token)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return err
	}
	if len(b) > maxResponseBytes {
		return errors.New("answer too large")
	}
	if err := json.Unmarshal(b, into); err != nil {
		return fmt.Errorf("decode answer: %w", err)
	}
	return nil
}

// reasonOf is the PDP's reason for the caller (AuthZEN reason_user), else
// for the operator (reason_admin), as short text for the log and the error.
func reasonOf(ctx map[string]any) string {
	for _, k := range []string{"reason_user", "reason_admin", "reason"} {
		v, ok := ctx[k]
		if !ok {
			continue
		}
		var s string
		if str, ok := v.(string); ok {
			s = str
		} else if b, err := json.Marshal(v); err == nil {
			s = string(b)
		}
		if len(s) > maxReasonBytes {
			s = s[:maxReasonBytes]
		}
		return s
	}
	return ""
}

func cacheKey(ev Evaluation) [32]byte {
	b, _ := json.Marshal(ev)
	return sha256.Sum256(b)
}

func (p *PDP) cached(key [32]byte) (cached, bool) {
	if p.ttl <= 0 {
		return cached{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	c, ok := p.cache[key]
	if !ok || !p.now().Before(c.expires) {
		delete(p.cache, key)
		return cached{}, false
	}
	return c, true
}

func (p *PDP) store(key [32]byte, allow bool, reason string) {
	if p.ttl <= 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.cache) >= p.size {
		// Simple bound: start over rather than track recency.
		p.cache = map[[32]byte]cached{}
	}
	p.cache[key] = cached{allow: allow, reason: reason, expires: p.now().Add(p.ttl)}
}

var (
	_ authz.Authorizer      = (*PDP)(nil)
	_ authz.BatchAuthorizer = (*PDP)(nil)
	_ authz.Narrower        = (*PDP)(nil)
)
