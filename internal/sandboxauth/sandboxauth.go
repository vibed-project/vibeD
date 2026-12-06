// Package sandboxauth authenticates controller → sandbox-agent calls with
// short-lived, audience-bound Ed25519 tokens.
//
// The controller holds the private key and mints one token per call. Each
// token names exactly one target pod (aud = the pod's UID) and one action, and
// expires within MaxTTL. Sandboxes hold only public keys. A sandbox therefore
// has nothing secret to leak, and a token captured from (or sent to) one
// sandbox is rejected by every other one.
//
// Tokens are compact JWS (RFC 7515) with alg "EdDSA" (RFC 8037), parsed
// strictly: one fixed header and claim set, no alg negotiation, a size cap.
// Only the standard library is used, so the agent binary stays small and the
// verify path stays auditable.
package sandboxauth

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

const (
	// Issuer is the only accepted "iss".
	Issuer = "vibed-controller"
	// MaxTTL bounds a token's lifetime (exp - iat), both when minting and when
	// verifying, so a captured token is useless after at most a minute.
	MaxTTL = 60 * time.Second
	// DefaultSkew is the clock-skew allowance applied to iat and exp.
	DefaultSkew = 30 * time.Second
	// MaxTokenLen caps the input before any decoding work.
	MaxTokenLen = 2048
	// maxReplayEntries bounds the jti cache. Only tokens that already passed
	// signature and audience checks are recorded, so only the controller can
	// fill it; at one call per second it holds ~90 entries.
	maxReplayEntries = 10000

	alg = "EdDSA"
	typ = "JWT"
)

// Actions a token can authorize. The agent maps each control endpoint to one.
const (
	ActInject = "inject"
	ActStatus = "status"
	ActLogs   = "logs"
	ActStop   = "stop"

	// workerd loader actions (POST /deploy, DELETE /apps/<id>).
	ActDeploy = "deploy"
	ActRemove = "remove"
)

// WorkerdAudience is the token audience of a workerd loader replica. Loaders
// are StatefulSet pods with stable names, so the controller derives it from
// the replica index without a pod lookup. The "workerd/" prefix keeps it
// disjoint from sandbox audiences (pod UIDs).
func WorkerdAudience(namespace, pod string) string {
	return "workerd/" + namespace + "/" + pod
}

// BackendAudience is the audience for an agent run by a runtime backend
// plugin, for sandboxes that have no pod UID (e.g. a Substrate actor). The
// "backend/<name>/" prefix keeps it disjoint from pod UIDs and workerd
// audiences, so a backend can only ever mint tokens for its own sandboxes.
func BackendAudience(backend, id string) string {
	return "backend/" + backend + "/" + id
}

var (
	ErrMalformed      = errors.New("sandboxauth: malformed token")
	ErrUnknownKey     = errors.New("sandboxauth: unknown signing key")
	ErrSignature      = errors.New("sandboxauth: bad signature")
	ErrIssuer         = errors.New("sandboxauth: wrong issuer")
	ErrAudience       = errors.New("sandboxauth: token is for a different sandbox")
	ErrAction         = errors.New("sandboxauth: token does not authorize this action")
	ErrExpired        = errors.New("sandboxauth: token expired (agent clock skew?)")
	ErrNotYetValid    = errors.New("sandboxauth: token not yet valid (agent clock skew?)")
	ErrLifetime       = errors.New("sandboxauth: token lifetime exceeds MaxTTL")
	ErrReplay         = errors.New("sandboxauth: token already used")
	ErrReplayFull     = errors.New("sandboxauth: replay cache full")
	ErrNoIdentity     = errors.New("sandboxauth: verifier has no identity (self is empty)")
	ErrNoKeys         = errors.New("sandboxauth: no verification keys configured")
	errInvalidRequest = errors.New("sandboxauth: aud and act must be non-empty")
)

var b64 = base64.RawURLEncoding.Strict()

type header struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	Typ string `json:"typ,omitempty"`
}

type claims struct {
	Iss string `json:"iss"`
	Aud string `json:"aud"`
	Act string `json:"act"`
	Iat int64  `json:"iat"`
	Exp int64  `json:"exp"`
	Jti string `json:"jti"`
}

// KeyID derives a stable key id from a public key, so signer and verifier
// agree on kids without any configuration.
func KeyID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return b64.EncodeToString(sum[:8])
}

// Signer mints tokens. It is safe for concurrent use.
type Signer struct {
	key ed25519.PrivateKey
	kid string
	now func() time.Time
}

// NewSigner returns a Signer for key.
func NewSigner(key ed25519.PrivateKey) (*Signer, error) {
	if len(key) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("sandboxauth: private key has %d bytes, want %d", len(key), ed25519.PrivateKeySize)
	}
	return &Signer{key: key, kid: KeyID(key.Public().(ed25519.PublicKey)), now: time.Now}, nil
}

// KeyID returns the id of the signer's key.
func (s *Signer) KeyID() string { return s.kid }

// PublicKey returns the public half of the signing key, for publishing to
// sandboxes.
func (s *Signer) PublicKey() ed25519.PublicKey { return s.key.Public().(ed25519.PublicKey) }

// Mint returns a token that authorizes act against the sandbox whose identity
// is aud, valid for ttl (clamped to (0, MaxTTL]).
func (s *Signer) Mint(aud, act string, ttl time.Duration) (string, error) {
	if aud == "" || act == "" {
		return "", errInvalidRequest
	}
	if ttl <= 0 || ttl > MaxTTL {
		ttl = MaxTTL
	}
	var jti [16]byte
	if _, err := rand.Read(jti[:]); err != nil {
		return "", fmt.Errorf("sandboxauth: jti: %w", err)
	}
	now := s.now()
	h, err := json.Marshal(header{Alg: alg, Kid: s.kid, Typ: typ})
	if err != nil {
		return "", err
	}
	c, err := json.Marshal(claims{
		Iss: Issuer, Aud: aud, Act: act,
		Iat: now.Unix(), Exp: now.Add(ttl).Unix(),
		Jti: b64.EncodeToString(jti[:]),
	})
	if err != nil {
		return "", err
	}
	signing := b64.EncodeToString(h) + "." + b64.EncodeToString(c)
	sig := ed25519.Sign(s.key, []byte(signing))
	return signing + "." + b64.EncodeToString(sig), nil
}

// Verifier checks tokens for one sandbox. It is safe for concurrent use; keys
// can be replaced at runtime (rotation) with SetKeys.
type Verifier struct {
	self string
	skew time.Duration
	now  func() time.Time

	mu   sync.RWMutex
	keys map[string]ed25519.PublicKey

	replayMu sync.Mutex
	seen     map[string]time.Time // jti → when it can be forgotten
}

// NewVerifier returns a Verifier that accepts only tokens whose aud is self.
func NewVerifier(self string, keys ...ed25519.PublicKey) *Verifier {
	v := &Verifier{self: self, skew: DefaultSkew, now: time.Now, seen: map[string]time.Time{}}
	v.SetKeys(keys...)
	return v
}

// SetKeys replaces the accepted public keys. Keys of the wrong size are
// ignored.
func (v *Verifier) SetKeys(keys ...ed25519.PublicKey) {
	m := make(map[string]ed25519.PublicKey, len(keys))
	for _, k := range keys {
		if len(k) == ed25519.PublicKeySize {
			m[KeyID(k)] = k
		}
	}
	v.mu.Lock()
	v.keys = m
	v.mu.Unlock()
}

// NumKeys reports how many keys are loaded.
func (v *Verifier) NumKeys() int {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return len(v.keys)
}

// Verify checks that token authorizes act against this sandbox and records
// its jti so it cannot be used again. Callers should treat ErrUnknownKey as a
// hint to reload keys (and retry once), and every error as 401.
func (v *Verifier) Verify(token, act string) error {
	if v.self == "" {
		return ErrNoIdentity
	}
	if act == "" {
		return errInvalidRequest
	}
	if len(token) > MaxTokenLen {
		return ErrMalformed
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ErrMalformed
	}
	var h header
	if err := decodeStrict(parts[0], &h); err != nil {
		return ErrMalformed
	}
	if h.Alg != alg || h.Kid == "" || (h.Typ != "" && h.Typ != typ) {
		return ErrMalformed
	}

	v.mu.RLock()
	nkeys := len(v.keys)
	key, ok := v.keys[h.Kid]
	v.mu.RUnlock()
	if nkeys == 0 {
		return ErrNoKeys
	}
	if !ok {
		return ErrUnknownKey
	}
	sig, err := b64.DecodeString(parts[2])
	if err != nil || len(sig) != ed25519.SignatureSize {
		return ErrMalformed
	}
	if !ed25519.Verify(key, []byte(parts[0]+"."+parts[1]), sig) {
		return ErrSignature
	}

	var c claims
	if err := decodeStrict(parts[1], &c); err != nil {
		return ErrMalformed
	}
	if c.Jti == "" || c.Iat == 0 || c.Exp == 0 {
		return ErrMalformed
	}
	if c.Iss != Issuer {
		return ErrIssuer
	}
	if c.Aud != v.self {
		return ErrAudience
	}
	if c.Act != act {
		return ErrAction
	}
	iat, exp := time.Unix(c.Iat, 0), time.Unix(c.Exp, 0)
	if exp.Before(iat) || exp.Sub(iat) > MaxTTL {
		return ErrLifetime
	}
	now := v.now()
	if now.Add(v.skew).Before(iat) {
		return ErrNotYetValid
	}
	if !now.Add(-v.skew).Before(exp) {
		return ErrExpired
	}
	return v.recordJTI(c.Jti, exp.Add(v.skew), now)
}

func (v *Verifier) recordJTI(jti string, forgetAt, now time.Time) error {
	v.replayMu.Lock()
	defer v.replayMu.Unlock()
	if _, dup := v.seen[jti]; dup {
		return ErrReplay
	}
	if len(v.seen) >= maxReplayEntries {
		for k, t := range v.seen {
			if !now.Before(t) {
				delete(v.seen, k)
			}
		}
		if len(v.seen) >= maxReplayEntries {
			return ErrReplayFull
		}
	}
	v.seen[jti] = forgetAt
	return nil
}

// decodeStrict base64url-decodes seg and unmarshals it into dst, rejecting
// unknown fields and trailing data.
func decodeStrict(seg string, dst any) error {
	raw, err := b64.DecodeString(seg)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return ErrMalformed
	}
	return nil
}
