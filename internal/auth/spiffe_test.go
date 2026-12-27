package auth

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/spiffe/go-spiffe/v2/bundle/jwtbundle"
	"github.com/spiffe/go-spiffe/v2/bundle/x509bundle"
	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"github.com/spiffe/go-spiffe/v2/spiffetls/tlsconfig"
	"github.com/spiffe/go-spiffe/v2/svid/x509svid"

	"github.com/vibed-project/vibeD/internal/config"
)

var spiffeQuiet = slog.New(slog.NewTextHandler(io.Discard, nil))

const (
	td        = "example.org"
	serverID  = "spiffe://example.org/vibed/api"
	keeperID  = "spiffe://example.org/hived/prod/keeper"
	ciID      = "spiffe://example.org/ci/deployer"
	strangeID = "spiffe://example.org/someone/else"
)

// testCA issues X.509-SVIDs for one trust domain.
type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newTestCA(t *testing.T, domain string) testCA {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		URIs: []*url.URL{{Scheme: "spiffe", Host: domain}},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	return testCA{cert: cert, key: key}
}

func (ca testCA) svid(t *testing.T, id string, serial int64) *x509svid.SVID {
	t.Helper()
	sid := spiffeid.RequireFromString(id)
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	u, _ := url.Parse(id)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(serial), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		URIs:        []*url.URL{u},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	return &x509svid.SVID{ID: sid, Certificates: []*x509.Certificate{cert}, PrivateKey: key}
}

func (ca testCA) bundle() *x509bundle.Bundle {
	return x509bundle.FromX509Authorities(spiffeid.RequireTrustDomainFromString(td), []*x509.Certificate{ca.cert})
}

// rotatingSVID is an X.509-SVID source whose SVID can be replaced, like the
// Workload API's.
type rotatingSVID struct {
	mu   sync.Mutex
	svid *x509svid.SVID
}

func (r *rotatingSVID) GetX509SVID() (*x509svid.SVID, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.svid, nil
}

func (r *rotatingSVID) set(s *x509svid.SVID) {
	r.mu.Lock()
	r.svid = s
	r.mu.Unlock()
}

// jwtAuthority signs JWT-SVIDs for the trust domain.
type jwtAuthority struct {
	kid string
	key *ecdsa.PrivateKey
}

func newJWTAuthority(kid string) jwtAuthority {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	return jwtAuthority{kid: kid, key: key}
}

func (a jwtAuthority) sign(t *testing.T, over map[string]any) string {
	t.Helper()
	c := map[string]any{"sub": ciID, "aud": []string{"vibed"}, "exp": time.Now().Add(5 * time.Minute).Unix(), "iat": time.Now().Unix()}
	for k, v := range over {
		if v == nil {
			delete(c, k)
		} else {
			c[k] = v
		}
	}
	enc := func(v any) string {
		b, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	in := enc(map[string]string{"alg": "ES256", "kid": a.kid, "typ": "JWT"}) + "." + enc(c)
	sum := sha256.Sum256([]byte(in))
	r, s, err := ecdsa.Sign(rand.Reader, a.key, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return in + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func jwtBundle(authorities ...jwtAuthority) *jwtbundle.Bundle {
	b := jwtbundle.New(spiffeid.RequireTrustDomainFromString(td))
	for _, a := range authorities {
		_ = b.AddJWTAuthority(a.kid, crypto.PublicKey(&a.key.PublicKey))
	}
	return b
}

type spiffeEnv struct {
	ca     testCA
	server *rotatingSVID
	jwt    jwtAuthority
	sp     *SPIFFE
}

func newSPIFFEEnv(t *testing.T) spiffeEnv {
	t.Helper()
	ca := newTestCA(t, td)
	srv := &rotatingSVID{svid: ca.svid(t, serverID, 100)}
	ja := newJWTAuthority("k1")
	cfg := config.SPIFFEConfig{
		TrustDomain: td,
		MTLS:        config.SPIFFEMTLSConfig{Addr: ":0", AllowedIDs: []string{keeperID, ciID}},
		JWT: config.SPIFFEJWTConfig{Audience: "vibed", Allowed: []config.SPIFFEPrincipal{
			{ID: ciID, Role: "admin"}, {ID: keeperID},
		}},
	}
	sp, err := NewSPIFFEFromSources(cfg, srv, ca.bundle(), jwtBundle(ja))
	if err != nil {
		t.Fatal(err)
	}
	return spiffeEnv{ca: ca, server: srv, jwt: ja, sp: sp}
}

// spiffeChain is the auth chain with an API key for alice and JWT-SVIDs, in
// front of a handler that reports the caller, its role and its peer.
func spiffeChain(t *testing.T, sp *SPIFFE, spiffeCfg config.SPIFFEConfig) http.Handler {
	t.Helper()
	cfg := config.AuthConfig{Enabled: true, Mode: "apikey", SPIFFE: spiffeCfg,
		APIKeys: []config.APIKeyConf{{Key: "alice-key", Name: "alice"}}}
	var opts []BuildOption
	if sp != nil {
		opts = append(opts, WithSPIFFE(sp))
	}
	mw, _, err := Build(cfg, nil, spiffeQuiet, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return mw(RoleMiddleware(nil, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peer, _ := PeerSPIFFEID(r)
		_, _ = io.WriteString(w, UserIDFromContext(r.Context())+" "+RoleFromContext(r.Context())+" "+peer.String())
	})))
}

func spiffeCfg() config.SPIFFEConfig {
	return config.SPIFFEConfig{TrustDomain: td, JWT: config.SPIFFEJWTConfig{Audience: "vibed",
		Allowed: []config.SPIFFEPrincipal{{ID: ciID, Role: "admin"}, {ID: keeperID}}}}
}

// tlsServer is h behind the mTLS listener config, as pkg/server runs it
// (httptest.StartTLS would add a certificate of its own).
type tlsServer struct{ URL string }

func mtlsServer(t *testing.T, sp *SPIFFE, h http.Handler) tlsServer {
	t.Helper()
	srv := httptest.NewUnstartedServer(h)
	srv.Listener = tls.NewListener(srv.Listener, sp.MTLSServerConfig())
	srv.Start()
	t.Cleanup(srv.Close)
	return tlsServer{URL: "https://" + srv.Listener.Addr().String()}
}

func mtlsClient(svid x509svid.Source, bundle x509bundle.Source) *http.Client {
	var c *tls.Config
	if svid == nil {
		c = tlsconfig.TLSClientConfig(bundle, tlsconfig.AuthorizeID(spiffeid.RequireFromString(serverID)))
	} else {
		c = tlsconfig.MTLSClientConfig(svid, bundle, tlsconfig.AuthorizeID(spiffeid.RequireFromString(serverID)))
	}
	return &http.Client{Transport: &http.Transport{TLSClientConfig: c}, Timeout: 5 * time.Second}
}

func get(c *http.Client, url, token string) (int, string, error) {
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), nil
}

func TestSPIFFEMTLSListener(t *testing.T) {
	e := newSPIFFEEnv(t)
	srv := mtlsServer(t, e.sp, spiffeChain(t, e.sp, spiffeCfg()))
	keeper := mtlsClient(e.ca.svid(t, keeperID, 2), e.ca.bundle())

	// An allowed SVID plus a bearer token: the SVID names the service, the
	// token the caller.
	if code, body, err := get(keeper, srv.URL+"/v1/apps", "alice-key"); err != nil || code != 200 || body != "apikey-alice user "+keeperID {
		t.Fatalf("keeper SVID + API key: %d %q %v", code, body, err)
	}
	// The SVID alone authenticates no one.
	if code, _, err := get(keeper, srv.URL+"/v1/apps", ""); err != nil || code != http.StatusUnauthorized {
		t.Fatalf("keeper SVID without a token: %d %v", code, err)
	}
	// No handshake for an SVID nobody listed, no client certificate, or a
	// certificate of another CA.
	other := newTestCA(t, td)
	for name, c := range map[string]*http.Client{
		"unlisted SVID":   mtlsClient(e.ca.svid(t, strangeID, 3), e.ca.bundle()),
		"no certificate":  mtlsClient(nil, e.ca.bundle()),
		"another CA's ID": mtlsClient(other.svid(t, keeperID, 4), e.ca.bundle()),
	} {
		if _, _, err := get(c, srv.URL+"/v1/apps", "alice-key"); err == nil {
			t.Errorf("%s: connected", name)
		}
	}
}

func TestSPIFFEMTLSRotatesTheServerSVID(t *testing.T) {
	e := newSPIFFEEnv(t)
	srv := mtlsServer(t, e.sp, spiffeChain(t, e.sp, spiffeCfg()))
	serial := func() int64 {
		c := mtlsClient(e.ca.svid(t, keeperID, 2), e.ca.bundle())
		c.Transport.(*http.Transport).DisableKeepAlives = true
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/healthz", nil)
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.TLS.PeerCertificates[0].SerialNumber.Int64()
	}
	if got := serial(); got != 100 {
		t.Fatalf("serial %d, want 100", got)
	}
	e.server.set(e.ca.svid(t, serverID, 101))
	if got := serial(); got != 101 {
		t.Fatalf("after rotation: serial %d, want 101", got)
	}
}

func TestSPIFFEJWTSVIDs(t *testing.T) {
	e := newSPIFFEEnv(t)
	h := spiffeChain(t, e.sp, spiffeCfg())
	do := func(token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/v1/apps", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := do(e.jwt.sign(t, nil)); rec.Code != 200 || rec.Body.String() != ciID+" admin " {
		t.Fatalf("CI JWT-SVID: %d %q", rec.Code, rec.Body.String())
	}
	if rec := do(e.jwt.sign(t, map[string]any{"sub": keeperID})); rec.Code != 200 || rec.Body.String() != keeperID+" user " {
		t.Fatalf("keeper JWT-SVID: %d %q", rec.Code, rec.Body.String())
	}
	stranger := newJWTAuthority("k1") // the same kid, a key nobody trusts
	for name, tok := range map[string]string{
		"wrong audience":         e.jwt.sign(t, map[string]any{"aud": []string{"routed"}}),
		"no audience":            e.jwt.sign(t, map[string]any{"aud": nil}),
		"expired":                e.jwt.sign(t, map[string]any{"exp": time.Now().Add(-time.Hour).Unix()}),
		"no expiry":              e.jwt.sign(t, map[string]any{"exp": nil}),
		"unknown kid":            newJWTAuthority("k9").sign(t, nil),
		"untrusted key":          stranger.sign(t, nil),
		"other trust domain":     e.jwt.sign(t, map[string]any{"sub": "spiffe://other.org/ci/deployer"}),
		"not in the allowlist":   e.jwt.sign(t, map[string]any{"sub": strangeID}),
		"tampered":               tamper(e.jwt.sign(t, nil)),
		"not a SPIFFE ID either": e.jwt.sign(t, map[string]any{"sub": "spiffe://"}),
	} {
		if rec := do(tok); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: %d %q, want 401", name, rec.Code, rec.Body.String())
		}
	}
	// API keys work as before.
	if rec := do("alice-key"); rec.Code != 200 || rec.Body.String() != "apikey-alice user " {
		t.Errorf("api key: %d %q", rec.Code, rec.Body.String())
	}
}

func tamper(tok string) string {
	parts := strings.Split(tok, ".")
	raw, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var c map[string]any
	_ = json.Unmarshal(raw, &c)
	c["sub"] = keeperID
	b, _ := json.Marshal(c)
	return parts[0] + "." + base64.RawURLEncoding.EncodeToString(b) + "." + parts[2]
}

// Over the mTLS listener a JWT-SVID must be the connection's own service.
func TestSPIFFEJWTSVIDMustMatchThePeer(t *testing.T) {
	e := newSPIFFEEnv(t)
	srv := mtlsServer(t, e.sp, spiffeChain(t, e.sp, spiffeCfg()))
	keeper := mtlsClient(e.ca.svid(t, keeperID, 2), e.ca.bundle())
	if code, _, err := get(keeper, srv.URL+"/v1/apps", e.jwt.sign(t, map[string]any{"sub": keeperID})); err != nil || code != 200 {
		t.Fatalf("keeper's own JWT-SVID: %d %v", code, err)
	}
	if code, _, err := get(keeper, srv.URL+"/v1/apps", e.jwt.sign(t, nil)); err != nil || code != http.StatusUnauthorized {
		t.Fatalf("CI's JWT-SVID over the keeper's connection: %d %v, want 401", code, err)
	}
}

func TestWithSPIFFEGuardsTheSPIFFEPrefix(t *testing.T) {
	e := newSPIFFEEnv(t)
	base := func(_ context.Context, token string, _ *http.Request) (*mcpauth.TokenInfo, error) {
		if token == "evil" {
			return &mcpauth.TokenInfo{UserID: ciID}, nil
		}
		return &mcpauth.TokenInfo{UserID: "bob"}, nil
	}
	v := withSPIFFE(e.sp, base, spiffeQuiet)
	if _, err := v(t.Context(), "evil", httptest.NewRequest(http.MethodGet, "/", nil)); err == nil {
		t.Error("another provider acts as a SPIFFE service")
	}
	// A JWT whose subject is no SPIFFE ID (an OIDC token) goes to base.
	oidc := e.jwt.sign(t, map[string]any{"sub": "bob"})
	if info, err := v(t.Context(), oidc, httptest.NewRequest(http.MethodGet, "/", nil)); err != nil || info.UserID != "bob" {
		t.Errorf("OIDC-like JWT: %+v %v", info, err)
	}
}

// Without auth.spiffe nothing changes: a JWT-SVID is an unknown bearer token.
func TestBuildWithoutSPIFFEIsUnchanged(t *testing.T) {
	e := newSPIFFEEnv(t)
	h := spiffeChain(t, nil, config.SPIFFEConfig{})
	req := httptest.NewRequest(http.MethodGet, "/v1/apps", nil)
	req.Header.Set("Authorization", "Bearer "+e.jwt.sign(t, nil))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("JWT-SVID without auth.spiffe: %d", rec.Code)
	}
	// And JWT-SVIDs configured without a source is a startup error.
	if _, _, err := Build(config.AuthConfig{Enabled: true, Mode: "apikey", SPIFFE: spiffeCfg(),
		APIKeys: []config.APIKeyConf{{Key: "k", Name: "n"}}}, nil, spiffeQuiet); err == nil {
		t.Fatal("auth.spiffe.jwt without a SPIFFE source builds")
	}
}

func TestNewSPIFFEFromSourcesRefuses(t *testing.T) {
	ca := newTestCA(t, td)
	for name, cfg := range map[string]config.SPIFFEConfig{
		"bad trust domain":     {TrustDomain: "Example Org", MTLS: config.SPIFFEMTLSConfig{Addr: ":1", AllowedIDs: []string{keeperID}}},
		"ID of another domain": {TrustDomain: td, MTLS: config.SPIFFEMTLSConfig{Addr: ":1", AllowedIDs: []string{"spiffe://other.org/x"}}},
		"bad ID":               {TrustDomain: td, MTLS: config.SPIFFEMTLSConfig{Addr: ":1", AllowedIDs: []string{"spiffe://example.org/a/../b"}}},
		"no allowed IDs":       {TrustDomain: td, MTLS: config.SPIFFEMTLSConfig{Addr: ":1"}},
		"no allowed services":  {TrustDomain: td, JWT: config.SPIFFEJWTConfig{Audience: "vibed"}},
	} {
		if _, err := NewSPIFFEFromSources(cfg, ca.svid(t, serverID, 1), ca.bundle(), jwtBundle()); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// NewSPIFFE fails closed when the Workload API can't be reached.
func TestNewSPIFFEWithoutAWorkloadAPI(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	_, err := NewSPIFFE(ctx, config.SPIFFEConfig{TrustDomain: td, WorkloadAPIAddr: "unix://" + t.TempDir() + "/none.sock",
		MTLS: config.SPIFFEMTLSConfig{Addr: ":1", AllowedIDs: []string{keeperID}}}, spiffeQuiet)
	if err == nil {
		t.Fatal("started without a Workload API")
	}
}
