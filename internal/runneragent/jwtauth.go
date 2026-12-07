package runneragent

import (
	"crypto/ed25519"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/vibed-project/vibeD/internal/sandboxauth"
)

// keyReloadInterval rate-limits re-reading the public-key directory on an
// unknown kid, so garbage tokens can't turn into a disk-read loop.
const keyReloadInterval = 10 * time.Second

// JWTAuth verifies per-sandbox control-API tokens (see internal/sandboxauth).
// The sandbox holds only public keys, so nothing it can leak authorizes calls
// against any other sandbox. In this mode the legacy shared bearer token is
// never accepted.
type JWTAuth struct {
	v      *sandboxauth.Verifier
	load   func() ([]ed25519.PublicKey, error)
	logger *slog.Logger
	now    func() time.Time

	mu         sync.Mutex
	lastReload time.Time
}

// NewJWTAuth returns a JWTAuth for the sandbox identified by self (its pod
// UID), with keys read from pubkeysDir (a mounted ConfigMap). A missing or
// empty dir is not fatal: the agent may boot before the controller publishes
// the keys, and every call is then rejected until they appear.
func NewJWTAuth(self, pubkeysDir string, logger *slog.Logger) (*JWTAuth, error) {
	if self == "" {
		return nil, errors.New("jwt agent auth needs the sandbox identity (VIBED_POD_UID) but it is empty")
	}
	return newJWTAuth(sandboxauth.NewVerifier(self), func() ([]ed25519.PublicKey, error) {
		return sandboxauth.LoadPublicKeysDir(pubkeysDir)
	}, logger), nil
}

// NewJWTAuthPEM is NewJWTAuth with the public keys given as PEM (the
// VIBED_AGENT_PUBKEYS env var) instead of a mounted dir, for sandboxes that
// can't mount files, such as Substrate actors whose definition is a template.
// The keys are fixed for the agent's lifetime: rotating them means a new
// template. They are public, so carrying them in env (and in a snapshot) is
// fine.
func NewJWTAuthPEM(self string, pemKeys []byte, logger *slog.Logger) (*JWTAuth, error) {
	if self == "" {
		return nil, errors.New("jwt agent auth needs the sandbox identity (VIBED_POD_UID) but it is empty")
	}
	keys, err := sandboxauth.ParsePublicKeysPEM(pemKeys)
	if err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		return nil, errors.New("VIBED_AGENT_PUBKEYS holds no public keys")
	}
	return newJWTAuth(sandboxauth.NewVerifier(self), func() ([]ed25519.PublicKey, error) { return keys, nil }, logger), nil
}

func newJWTAuth(v *sandboxauth.Verifier, load func() ([]ed25519.PublicKey, error), logger *slog.Logger) *JWTAuth {
	if logger == nil {
		logger = slog.Default()
	}
	j := &JWTAuth{v: v, load: load, logger: logger, now: time.Now}
	j.reload(true)
	return j
}

// Verify checks token for act. On an unknown key (rotation) or no keys yet,
// it reloads the key dir, at most once per keyReloadInterval, and retries once.
func (j *JWTAuth) Verify(token, act string) error {
	err := j.v.Verify(token, act)
	if (errors.Is(err, sandboxauth.ErrUnknownKey) || errors.Is(err, sandboxauth.ErrNoKeys)) && j.reload(false) {
		err = j.v.Verify(token, act)
	}
	return err
}

// reload re-reads the keys. It reports whether a reload actually happened.
// A failed read keeps the previous keys.
func (j *JWTAuth) reload(force bool) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	now := j.now()
	if !force && now.Sub(j.lastReload) < keyReloadInterval {
		return false
	}
	j.lastReload = now
	keys, err := j.load()
	if err != nil {
		j.logger.Warn("reading agent public keys failed; keeping previous keys", "error", err)
		return false
	}
	j.v.SetKeys(keys...)
	if len(keys) == 0 {
		j.logger.Warn("no agent public keys yet; control API rejects all calls until the controller publishes them")
	}
	return true
}
