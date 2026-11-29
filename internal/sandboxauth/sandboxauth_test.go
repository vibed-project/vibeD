package sandboxauth

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const podA = "4a38c793-0f49-4234-8e96-f401d3afe04f"
const podB = "10e2dc08-f5cd-4cbf-bc14-786c3dc5ec5c"

func newKey(t testing.TB) ed25519.PrivateKey {
	t.Helper()
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func newSigner(t testing.TB, k ed25519.PrivateKey, now time.Time) *Signer {
	t.Helper()
	s, err := NewSigner(k)
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return now }
	return s
}

func newVerifier(self string, now time.Time, keys ...ed25519.PublicKey) *Verifier {
	v := NewVerifier(self, keys...)
	v.now = func() time.Time { return now }
	return v
}

func mustMint(t testing.TB, s *Signer, aud, act string) string {
	t.Helper()
	tok, err := s.Mint(aud, act, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// craft signs an arbitrary header/claims pair, to test claim checks that a
// well-behaved Signer would never produce.
func craft(t testing.TB, k ed25519.PrivateKey, h, c any) string {
	t.Helper()
	hb, _ := json.Marshal(h)
	cb, _ := json.Marshal(c)
	signing := b64.EncodeToString(hb) + "." + b64.EncodeToString(cb)
	return signing + "." + b64.EncodeToString(ed25519.Sign(k, []byte(signing)))
}

func TestRoundTrip(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	k := newKey(t)
	s := newSigner(t, k, now)
	v := newVerifier(podA, now, s.PublicKey())
	if err := v.Verify(mustMint(t, s, podA, ActInject), ActInject); err != nil {
		t.Fatalf("valid token rejected: %v", err)
	}
}

func TestRejections(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	k := newKey(t)
	s := newSigner(t, k, now)
	pub := s.PublicKey()
	kid := s.KeyID()
	hdr := header{Alg: alg, Kid: kid, Typ: typ}
	good := func() claims {
		return claims{Iss: Issuer, Aud: podA, Act: ActInject, Iat: now.Unix(), Exp: now.Add(30 * time.Second).Unix(), Jti: "j1"}
	}
	with := func(f func(*claims)) claims { c := good(); f(&c); return c }

	other := newSigner(t, newKey(t), now)

	cases := []struct {
		name  string
		token string
		self  string
		act   string
		keys  []ed25519.PublicKey
		want  error
	}{
		{"wrong audience (token for B replayed to A)", mustMint(t, s, podB, ActInject), podA, ActInject, nil, ErrAudience},
		{"wrong action", mustMint(t, s, podA, ActStatus), podA, ActInject, nil, ErrAction},
		{"expired", craft(t, k, hdr, with(func(c *claims) { c.Iat = now.Add(-2 * time.Minute).Unix(); c.Exp = now.Add(-time.Minute).Unix() })), podA, ActInject, nil, ErrExpired},
		{"not yet valid", craft(t, k, hdr, with(func(c *claims) { c.Iat = now.Add(2 * time.Minute).Unix(); c.Exp = now.Add(150 * time.Second).Unix() })), podA, ActInject, nil, ErrNotYetValid},
		{"lifetime over MaxTTL", craft(t, k, hdr, with(func(c *claims) { c.Exp = now.Add(10 * time.Minute).Unix() })), podA, ActInject, nil, ErrLifetime},
		{"exp before iat", craft(t, k, hdr, with(func(c *claims) { c.Exp = c.Iat - 1 })), podA, ActInject, nil, ErrLifetime},
		{"wrong issuer", craft(t, k, hdr, with(func(c *claims) { c.Iss = "someone-else" })), podA, ActInject, nil, ErrIssuer},
		{"missing jti", craft(t, k, hdr, with(func(c *claims) { c.Jti = "" })), podA, ActInject, nil, ErrMalformed},
		{"unknown claim", craft(t, k, hdr, map[string]any{"iss": Issuer, "aud": podA, "act": ActInject, "iat": now.Unix(), "exp": now.Add(time.Second).Unix(), "jti": "x", "admin": true}), podA, ActInject, nil, ErrMalformed},
		{"signed by another key with our kid", craft(t, other.key, hdr, good()), podA, ActInject, nil, ErrSignature},
		{"unknown kid", mustMint(t, other, podA, ActInject), podA, ActInject, nil, ErrUnknownKey},
		{"alg none", craft(t, k, header{Alg: "none", Kid: kid}, good()), podA, ActInject, nil, ErrMalformed},
		{"alg HS256", craft(t, k, header{Alg: "HS256", Kid: kid}, good()), podA, ActInject, nil, ErrMalformed},
		{"wrong typ", craft(t, k, header{Alg: alg, Kid: kid, Typ: "at+jwt"}, good()), podA, ActInject, nil, ErrMalformed},
		{"empty self never matches empty aud", craft(t, k, hdr, with(func(c *claims) { c.Aud = "" })), "", ActInject, nil, ErrNoIdentity},
		{"no keys loaded", mustMint(t, s, podA, ActInject), podA, ActInject, []ed25519.PublicKey{}, ErrNoKeys},
		{"two segments", "a.b", podA, ActInject, nil, ErrMalformed},
		{"four segments", mustMint(t, s, podA, ActInject) + ".x", podA, ActInject, nil, ErrMalformed},
		{"oversize", strings.Repeat("a", MaxTokenLen+1), podA, ActInject, nil, ErrMalformed},
		{"padded base64", strings.Replace(mustMint(t, s, podA, ActInject), ".", "=.", 1), podA, ActInject, nil, ErrMalformed},
		{"legacy bearer token", "0123456789abcdef0123456789abcdef", podA, ActInject, nil, ErrMalformed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			keys := tc.keys
			if keys == nil {
				keys = []ed25519.PublicKey{pub}
			}
			v := newVerifier(tc.self, now, keys...)
			err := v.Verify(tc.token, tc.act)
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestTamperedPayloadRejected(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s := newSigner(t, newKey(t), now)
	tok := mustMint(t, s, podB, ActInject)
	parts := strings.Split(tok, ".")
	var c claims
	if err := decodeStrict(parts[1], &c); err != nil {
		t.Fatal(err)
	}
	c.Aud = podA
	cb, _ := json.Marshal(c)
	forged := parts[0] + "." + b64.EncodeToString(cb) + "." + parts[2]
	if err := newVerifier(podA, now, s.PublicKey()).Verify(forged, ActInject); !errors.Is(err, ErrSignature) {
		t.Fatalf("re-targeted token: got %v, want ErrSignature", err)
	}
}

func TestReplayRejected(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s := newSigner(t, newKey(t), now)
	v := newVerifier(podA, now, s.PublicKey())
	tok := mustMint(t, s, podA, ActInject)
	if err := v.Verify(tok, ActInject); err != nil {
		t.Fatal(err)
	}
	if err := v.Verify(tok, ActInject); !errors.Is(err, ErrReplay) {
		t.Fatalf("second use: got %v, want ErrReplay", err)
	}
	// A rejected token must not burn its jti: the same token presented for the
	// wrong action first, then the right one, still verifies once.
	tok2 := mustMint(t, s, podA, ActInject)
	if err := v.Verify(tok2, ActStop); !errors.Is(err, ErrAction) {
		t.Fatal(err)
	}
	if err := v.Verify(tok2, ActInject); err != nil {
		t.Fatalf("jti consumed by a rejected attempt: %v", err)
	}
}

func TestReplayCacheEvictsExpired(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s := newSigner(t, newKey(t), now)
	v := newVerifier(podA, now, s.PublicKey())
	for i := 0; i < maxReplayEntries; i++ {
		v.seen[string(rune(i))+"-old"] = now.Add(-time.Second)
	}
	if err := v.Verify(mustMint(t, s, podA, ActStatus), ActStatus); err != nil {
		t.Fatalf("full cache of expired entries not pruned: %v", err)
	}
	if len(v.seen) != 1 {
		t.Fatalf("cache size after prune = %d, want 1", len(v.seen))
	}
	for i := 0; i < maxReplayEntries; i++ {
		v.seen[string(rune(i))+"-live"] = now.Add(time.Minute)
	}
	if err := v.Verify(mustMint(t, s, podA, ActStatus), ActStatus); !errors.Is(err, ErrReplayFull) {
		t.Fatalf("full live cache: got %v, want ErrReplayFull (fail closed)", err)
	}
}

func TestClockSkewTolerated(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s := newSigner(t, newKey(t), now)
	tok := mustMint(t, s, podA, ActInject)
	// Agent clock 20s behind the controller: iat is in its future, within skew.
	if err := newVerifier(podA, now.Add(-20*time.Second), s.PublicKey()).Verify(tok, ActInject); err != nil {
		t.Fatalf("20s skew rejected: %v", err)
	}
}

func TestRotation(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	oldS := newSigner(t, newKey(t), now)
	newS := newSigner(t, newKey(t), now)
	v := newVerifier(podA, now, oldS.PublicKey(), newS.PublicKey())
	for _, s := range []*Signer{oldS, newS} {
		if err := v.Verify(mustMint(t, s, podA, ActInject), ActInject); err != nil {
			t.Fatalf("kid %s rejected during overlap: %v", s.KeyID(), err)
		}
	}
	v.SetKeys(newS.PublicKey())
	if err := v.Verify(mustMint(t, oldS, podA, ActInject), ActInject); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("retired key: got %v, want ErrUnknownKey", err)
	}
}

func TestMintValidation(t *testing.T) {
	s := newSigner(t, newKey(t), time.Unix(1_800_000_000, 0))
	if _, err := s.Mint("", ActInject, time.Second); err == nil {
		t.Error("empty aud accepted")
	}
	if _, err := s.Mint(podA, "", time.Second); err == nil {
		t.Error("empty act accepted")
	}
	tok, err := s.Mint(podA, ActInject, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	var c claims
	if err := decodeStrict(strings.Split(tok, ".")[1], &c); err != nil {
		t.Fatal(err)
	}
	if got := time.Duration(c.Exp-c.Iat) * time.Second; got != MaxTTL {
		t.Errorf("ttl clamped to %v, want %v", got, MaxTTL)
	}
	if len(tok) > MaxTokenLen {
		t.Errorf("minted token %d bytes exceeds MaxTokenLen", len(tok))
	}
	if _, err := NewSigner(ed25519.PrivateKey{1, 2, 3}); err == nil {
		t.Error("short private key accepted")
	}
}

func TestPEMRoundTripAndDir(t *testing.T) {
	// The exact PKCS#8 shape Helm's genPrivateKey "ed25519" emits.
	const helmKey = "-----BEGIN PRIVATE KEY-----\nMC4CAQAwBQYDK2VwBCIEIEes3pkGZWW38hmDdGGxYbv5Kr64A4Myq40viuBUoONu\n-----END PRIVATE KEY-----\n"
	priv, err := ParsePrivateKeyPEM([]byte(helmKey))
	if err != nil {
		t.Fatalf("helm key: %v", err)
	}
	s, err := NewSigner(priv)
	if err != nil {
		t.Fatal(err)
	}
	pubPEM, err := MarshalPublicKeyPEM(s.PublicKey())
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	// Mimic a ConfigMap mount: real files under ..data, symlinks at top level.
	data := filepath.Join(dir, "..2026_11_29")
	if err := os.Mkdir(data, 0o755); err != nil {
		t.Fatal(err)
	}
	other, _ := MarshalPublicKeyPEM(newSigner(t, newKey(t), time.Now()).PublicKey())
	if err := os.WriteFile(filepath.Join(data, "current.pem"), pubPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "next.pem"), other, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Base(data), filepath.Join(dir, "..data")); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"current.pem", "next.pem"} {
		if err := os.Symlink(filepath.Join("..data", n), filepath.Join(dir, n)); err != nil {
			t.Fatal(err)
		}
	}
	keys, err := LoadPublicKeysDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 2 {
		t.Fatalf("loaded %d keys, want 2 (..data entries must be skipped)", len(keys))
	}
	if KeyID(keys[0]) != s.KeyID() && KeyID(keys[1]) != s.KeyID() {
		t.Error("published key not among loaded keys")
	}

	if keys, err := LoadPublicKeysDir(filepath.Join(dir, "absent")); err != nil || keys != nil {
		t.Errorf("missing dir: got (%v, %v), want (nil, nil)", keys, err)
	}
	if _, err := ParsePublicKeysPEM([]byte(helmKey)); err == nil {
		t.Error("private key accepted as a public key")
	}
	if _, err := ParsePrivateKeyPEM(pubPEM); err == nil {
		t.Error("public key accepted as a private key")
	}
}

func FuzzVerify(f *testing.F) {
	now := time.Unix(1_800_000_000, 0)
	k := newKey(f)
	s := newSigner(f, k, now)
	valid := mustMint(f, s, podA, ActInject)
	f.Add(valid)
	f.Add("")
	f.Add("..")
	f.Add("eyJhbGciOiJub25lIn0.e30.")
	f.Fuzz(func(t *testing.T, tok string) {
		v := newVerifier(podA, now, s.PublicKey())
		err := v.Verify(tok, ActInject)
		if err == nil && tok != valid {
			// Ed25519 signatures are non-malleable and base64 is strict, so
			// the only accepted string is the one the signer produced.
			t.Fatalf("accepted a token the signer never minted: %q", tok)
		}
	})
}
