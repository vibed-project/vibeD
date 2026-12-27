package auth

// Tokens of a hiveD Keeper (docs/docs/configuration/authentication.md,
// "hiveD Keeper tokens"; vibeD ADR-0003). The Keeper signs PASETO v4.public
// tokens with Ed25519; vibeD verifies them offline against the public keys
// of the hives it trusts and fetches nothing per request.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"aidanwoods.dev/go-paseto"
	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"

	"github.com/vibed-project/vibeD/internal/config"
)

const (
	// HivedTokenPrefix starts every Keeper token.
	HivedTokenPrefix = "v4.public."
	// HivedIssuer is the iss claim of the Keeper's own tokens.
	HivedIssuer = "hived-keeper"
	// HivedDefaultAudience is the aud claim vibeD expects unless configured.
	HivedDefaultAudience = "vibed"
	// HivedUserIDPrefix starts the user ID of every hive. Only the Keeper
	// verifier produces it: while hives are trusted, a token of another mode
	// whose user ID starts with it is refused.
	HivedUserIDPrefix = "hived:"

	hivedSkew            = 60 * time.Second
	hivedMaxRunTTL       = 24 * time.Hour
	hivedMaxOperatorTTL  = 7 * 24 * time.Hour
	hivedMaxTokenBytes   = 8 << 10
	hivedMaxKeySetBytes  = 1 << 20
	hivedDefaultRefresh  = 5 * time.Minute
	hivedKeyFetchTimeout = 10 * time.Second
)

// Uses of a Keeper token vibeD accepts.
const (
	HivedUseRun      = "run"
	HivedUseOperator = "operator"
)

// HivePrincipal is what a verified Keeper token says. Every field comes from
// the signed token, never from the request.
type HivePrincipal struct {
	Hive string
	// Use is HivedUseRun or HivedUseOperator.
	Use     string
	Subject string
	// Colony is empty only for an operator token for all colonies.
	Colony       string
	AllColonies  bool
	Agent        string
	AgentVersion string
	// Run and Attempt are set for run tokens only.
	Run     string
	Attempt int32
	// OnBehalfOf and OnBehalfOfIss name the person the Run acts for, when
	// the Keeper set them.
	OnBehalfOf    string
	OnBehalfOfIss string
}

// UserID is the hive's user ID: the owner of the jobs its tokens create.
func (p HivePrincipal) UserID() string { return HivedUserIDPrefix + p.Hive }

// hivedExtra is the TokenInfo.Extra key of a verified Keeper token. Its value
// is of an unexported type, so no other verifier can produce one.
const hivedExtra = "vibed.hivedPrincipal"

type hivedAuth struct{ p HivePrincipal }

type hivedCtxKey struct{}

// HivePrincipalFromContext returns the Keeper token the request was
// authenticated with, if it was.
func HivePrincipalFromContext(ctx context.Context) (HivePrincipal, bool) {
	if a, ok := ctx.Value(hivedCtxKey{}).(hivedAuth); ok {
		return a.p, true
	}
	info := mcpauth.TokenInfoFromContext(ctx)
	if info == nil || info.Extra == nil {
		return HivePrincipal{}, false
	}
	a, ok := info.Extra[hivedExtra].(hivedAuth)
	if !ok {
		return HivePrincipal{}, false
	}
	return a.p, true
}

// WithHivePrincipal returns a context authenticated as p, for tests and
// background work on behalf of a hive.
func WithHivePrincipal(ctx context.Context, p HivePrincipal) context.Context {
	return context.WithValue(WithUserID(ctx, p.UserID()), hivedCtxKey{}, hivedAuth{p: p})
}

// IsHivedToken reports whether a bearer value is meant as a Keeper token.
func IsHivedToken(token string) bool { return strings.HasPrefix(token, HivedTokenPrefix) }

// hivedLabelValue is what a hive, colony or run must look like: a valid
// Kubernetes label value, so that a job can be labelled with it unchanged.
var hivedLabelValue = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._-]{0,61}[A-Za-z0-9])?$`)

// hivedKey is one trusted key and the hive it belongs to.
type hivedKey struct {
	hive string
	key  paseto.V4AsymmetricPublicKey
}

// HivedVerifier verifies Keeper tokens of the configured hives.
type HivedVerifier struct {
	audience string
	logger   *slog.Logger
	now      func() time.Time

	mu sync.RWMutex
	// static are the configured keys; fetched the keys read from each
	// hive's keysURL. A kid names one key: the same kid for two hives is a
	// configuration error, or a fetched key set that is ignored.
	static  map[string]hivedKey
	fetched map[string]map[string]hivedKey // hive -> kid -> key
}

// hivedKeyID derives a key's ID as the Keeper does: "k-" and the first 8
// bytes of the SHA-256 of the key, in hex. Deriving it means no configured
// or fetched kid has to be trusted.
func hivedKeyID(k paseto.V4AsymmetricPublicKey) string {
	sum := sha256.Sum256(k.ExportBytes())
	return "k-" + hex.EncodeToString(sum[:8])
}

func parseHivedKey(s string) (paseto.V4AsymmetricPublicKey, error) {
	k, err := paseto.NewV4AsymmetricPublicKeyFromHex(strings.TrimSpace(s))
	if err != nil {
		return paseto.V4AsymmetricPublicKey{}, errors.New("not an Ed25519 public key in hex")
	}
	return k, nil
}

// NewHivedVerifier builds the verifier for cfg. It reads each keysURL once
// before returning, and keeps reading it every keysRefresh until ctx ends. A
// keysURL that can't be read at startup is logged, not fatal: that hive's
// tokens are refused until the key set has been read.
func NewHivedVerifier(ctx context.Context, cfg config.HivedAuthConfig, client *http.Client, logger *slog.Logger) (*HivedVerifier, error) {
	if logger == nil {
		logger = slog.Default()
	}
	v := &HivedVerifier{
		audience: cfg.Audience,
		logger:   logger,
		now:      time.Now,
		static:   map[string]hivedKey{},
		fetched:  map[string]map[string]hivedKey{},
	}
	if v.audience == "" {
		v.audience = HivedDefaultAudience
	}
	for _, h := range cfg.Hives {
		if !hivedLabelValue.MatchString(h.Name) {
			return nil, fmt.Errorf("auth.hived: invalid hive name %q", h.Name)
		}
		for i, s := range h.Keys {
			k, err := parseHivedKey(s)
			if err != nil {
				return nil, fmt.Errorf("auth.hived.hives[%q].keys[%d]: %w", h.Name, i, err)
			}
			kid := hivedKeyID(k)
			if prev, dup := v.static[kid]; dup && prev.hive != h.Name {
				return nil, fmt.Errorf("auth.hived: key %s is listed for hives %q and %q", kid, prev.hive, h.Name)
			}
			v.static[kid] = hivedKey{hive: h.Name, key: k}
		}
	}
	if client == nil {
		client = &http.Client{Timeout: hivedKeyFetchTimeout}
	}
	for _, h := range cfg.Hives {
		if h.KeysURL == "" {
			continue
		}
		h := h
		if err := v.refresh(ctx, client, h.Name, h.KeysURL); err != nil {
			logger.Warn("hiveD keys: first read failed; this hive's tokens are refused until it succeeds",
				"hive", h.Name, "url", h.KeysURL, "error", err)
		}
		every := h.KeysRefresh
		if every <= 0 {
			every = hivedDefaultRefresh
		}
		go func() {
			t := time.NewTicker(every)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					if err := v.refresh(ctx, client, h.Name, h.KeysURL); err != nil {
						logger.Warn("hiveD keys: read failed; keeping the keys read last", "hive", h.Name, "url", h.KeysURL, "error", err)
					}
				}
			}
		}()
	}
	return v, nil
}

// hivedKeySet is the body of /.well-known/hived-keys.json.
type hivedKeySet struct {
	Keys []struct {
		KID string `json:"kid"`
		Hex string `json:"public_key_hex"`
	} `json:"keys"`
}

// refresh reads hive's key set from url and replaces the keys read before.
func (v *HivedVerifier) refresh(ctx context.Context, client *http.Client, hive, url string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, hivedMaxKeySetBytes+1))
	if err != nil {
		return err
	}
	if len(body) > hivedMaxKeySetBytes {
		return errors.New("key set too large")
	}
	var set hivedKeySet
	if err := json.Unmarshal(body, &set); err != nil {
		return fmt.Errorf("decode key set: %w", err)
	}
	keys := map[string]hivedKey{}
	for i, k := range set.Keys {
		pk, err := parseHivedKey(k.Hex)
		if err != nil {
			return fmt.Errorf("key %d: %w", i, err)
		}
		kid := hivedKeyID(pk)
		if k.KID != "" && k.KID != kid {
			return fmt.Errorf("key %d: kid %q does not match the key (%s)", i, k.KID, kid)
		}
		keys[kid] = hivedKey{hive: hive, key: pk}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	for kid := range keys {
		if s, ok := v.static[kid]; ok && s.hive != hive {
			return fmt.Errorf("key %s is configured for hive %q", kid, s.hive)
		}
		for other, ks := range v.fetched {
			if _, ok := ks[kid]; ok && other != hive {
				return fmt.Errorf("key %s was read for hive %q", kid, other)
			}
		}
	}
	v.fetched[hive] = keys
	return nil
}

func (v *HivedVerifier) key(kid string) (hivedKey, bool) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	if k, ok := v.static[kid]; ok {
		return k, true
	}
	for _, ks := range v.fetched {
		if k, ok := ks[kid]; ok {
			return k, true
		}
	}
	return hivedKey{}, false
}

// hivedClaims are the claims vibeD reads.
type hivedClaims struct {
	Use           string          `json:"use"`
	Hive          string          `json:"hive"`
	Colony        string          `json:"colony"`
	AllColonies   bool            `json:"allColonies"`
	Agent         string          `json:"agent"`
	AgentVersion  string          `json:"agentVersion"`
	Run           string          `json:"run"`
	Attempt       int32           `json:"attempt"`
	OnBehalfOf    string          `json:"onBehalfOf"`
	OnBehalfOfIss string          `json:"onBehalfOfIss"`
	Aud           json.RawMessage `json:"aud"`
}

// ErrHivedToken is wrapped by every refusal of Verify. The rest of the
// message says why, for logs; it never contains the token.
var ErrHivedToken = errors.New("not a valid hiveD Keeper token")

func refuse(why string) error { return fmt.Errorf("%w: %s", ErrHivedToken, why) }

// Verify checks a Keeper token and returns what it says.
func (v *HivedVerifier) Verify(token string) (HivePrincipal, time.Time, error) {
	if !IsHivedToken(token) || len(token) > hivedMaxTokenBytes {
		return HivePrincipal{}, time.Time{}, refuse("malformed")
	}
	parser := paseto.NewParserWithoutExpiryCheck()
	// The footer only picks a key; the signature covers it.
	raw, err := parser.UnsafeParseFooter(paseto.V4Public, token)
	if err != nil {
		return HivePrincipal{}, time.Time{}, refuse("malformed")
	}
	var footer struct {
		KID string `json:"kid"`
	}
	if err := json.Unmarshal(raw, &footer); err != nil || footer.KID == "" {
		return HivePrincipal{}, time.Time{}, refuse("no key id")
	}
	hk, ok := v.key(footer.KID)
	if !ok {
		return HivePrincipal{}, time.Time{}, refuse("unknown key id")
	}
	tok, err := parser.ParseV4Public(hk.key, token, nil)
	if err != nil {
		return HivePrincipal{}, time.Time{}, refuse("bad signature")
	}
	if iss, err := tok.GetIssuer(); err != nil || iss != HivedIssuer {
		return HivePrincipal{}, time.Time{}, refuse("wrong issuer")
	}
	now := v.now()
	exp, err := tok.GetExpiration()
	if err != nil || !now.Add(-hivedSkew).Before(exp) {
		return HivePrincipal{}, time.Time{}, refuse("expired")
	}
	nbf, err := tok.GetNotBefore()
	if err != nil || nbf.After(now.Add(hivedSkew)) {
		return HivePrincipal{}, time.Time{}, refuse("not yet valid")
	}
	var c hivedClaims
	if err := json.Unmarshal(tok.ClaimsJSON(), &c); err != nil {
		return HivePrincipal{}, time.Time{}, refuse("malformed claims")
	}
	var aud string
	if err := json.Unmarshal(c.Aud, &aud); err != nil || aud != v.audience {
		return HivePrincipal{}, time.Time{}, refuse("wrong audience")
	}
	if c.Hive != hk.hive {
		return HivePrincipal{}, time.Time{}, refuse("signed with another hive's key")
	}
	sub, err := tok.GetSubject()
	if err != nil || sub == "" {
		return HivePrincipal{}, time.Time{}, refuse("no subject")
	}
	// A token valid for longer than the Keeper may issue one is refused:
	// there is no per-token revocation, so the lifetime bounds a leak.
	maxTTL := hivedMaxRunTTL
	switch c.Use {
	case HivedUseRun:
		if c.AllColonies || !hivedLabelValue.MatchString(c.Colony) || !hivedLabelValue.MatchString(c.Run) || c.Attempt < 1 {
			return HivePrincipal{}, time.Time{}, refuse("a run token needs a colony, a run and an attempt")
		}
	case HivedUseOperator:
		maxTTL = hivedMaxOperatorTTL
		if c.Run != "" || c.Attempt != 0 || (c.Colony == "") != c.AllColonies ||
			(c.Colony != "" && !hivedLabelValue.MatchString(c.Colony)) {
			return HivePrincipal{}, time.Time{}, refuse("an operator token needs one colony or all colonies, and no run")
		}
	default:
		return HivePrincipal{}, time.Time{}, refuse(fmt.Sprintf("use %q is not accepted", c.Use))
	}
	if exp.Sub(nbf) > maxTTL || exp.Sub(now) > maxTTL+hivedSkew {
		return HivePrincipal{}, time.Time{}, refuse("lifetime too long")
	}
	return HivePrincipal{
		Hive: c.Hive, Use: c.Use, Subject: sub, Colony: c.Colony, AllColonies: c.AllColonies,
		Agent: c.Agent, AgentVersion: c.AgentVersion, Run: c.Run, Attempt: c.Attempt,
		OnBehalfOf: c.OnBehalfOf, OnBehalfOfIss: c.OnBehalfOfIss,
	}, exp, nil
}

// TokenVerifier returns v as an MCP token verifier.
func (v *HivedVerifier) TokenVerifier() mcpauth.TokenVerifier {
	return func(_ context.Context, token string, req *http.Request) (*mcpauth.TokenInfo, error) {
		p, exp, err := v.Verify(token)
		if err != nil {
			path := ""
			if req != nil {
				path = req.URL.Path
			}
			v.logger.Info("hiveD token refused", "reason", strings.TrimPrefix(err.Error(), ErrHivedToken.Error()+": "), "path", path)
			return nil, mcpauth.ErrInvalidToken
		}
		return &mcpauth.TokenInfo{
			UserID:     p.UserID(),
			Expiration: exp,
			Extra:      map[string]any{hivedExtra: hivedAuth{p: p}},
		}, nil
	}
}

// withHived puts Keeper tokens in front of base: a token that starts with
// v4.public. goes to hived, every other one to base. A user ID from base
// that starts with HivedUserIDPrefix is refused, so that no other provider
// can act as a hive. base may be nil (mode "hived").
func withHived(hived mcpauth.TokenVerifier, base mcpauth.TokenVerifier) mcpauth.TokenVerifier {
	return func(ctx context.Context, token string, req *http.Request) (*mcpauth.TokenInfo, error) {
		if IsHivedToken(token) {
			return hived(ctx, token, req)
		}
		if base == nil {
			return nil, mcpauth.ErrInvalidToken
		}
		info, err := base(ctx, token, req)
		if err != nil {
			return nil, err
		}
		if info != nil && strings.HasPrefix(info.UserID, HivedUserIDPrefix) {
			return nil, mcpauth.ErrInvalidToken
		}
		return info, nil
	}
}

// hivedPaths are the endpoints a Keeper token may call: the jobs API and the
// capabilities it reads at startup.
func hivedPathAllowed(r *http.Request) bool {
	p := r.URL.Path
	if p == "/v1/capabilities" {
		return r.Method == http.MethodGet
	}
	return p == "/v1/jobs" || strings.HasPrefix(p, "/v1/jobs/")
}
