package vibedhttp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"aidanwoods.dev/go-paseto"

	vibedauth "github.com/vibed-project/vibeD/internal/auth"
	"github.com/vibed-project/vibeD/internal/config"
)

// testKeeper signs Keeper tokens like hiveD's internal/identity.
type testKeeper struct {
	hive string
	sk   paseto.V4AsymmetricSecretKey
}

func (k testKeeper) runToken(t *testing.T, colony, run string, extra map[string]any) string {
	t.Helper()
	pub := k.sk.Public()
	sum := sha256.Sum256(pub.ExportBytes())
	now := time.Now().UTC()
	c := map[string]any{
		"iss": "hived-keeper", "sub": run, "aud": "vibed", "use": "run", "hive": k.hive,
		"colony": colony, "agent": "a1", "run": run, "attempt": 1,
		"iat": now.Format(time.RFC3339), "nbf": now.Format(time.RFC3339), "exp": now.Add(time.Hour).Format(time.RFC3339),
	}
	for key, v := range extra {
		c[key] = v
	}
	raw, _ := json.Marshal(c)
	tok, err := paseto.NewTokenFromClaimsJSON(raw, []byte(`{"kid":"k-`+hex.EncodeToString(sum[:8])+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	return tok.V4Sign(k.sk, nil)
}

// keeperRouter is the jobs API behind the real auth chain: an API key for
// alice and the Keepers of prod and dev.
func keeperRouter(t *testing.T) (http.Handler, testKeeper, testKeeper) {
	t.Helper()
	prod := testKeeper{hive: "prod", sk: paseto.NewV4AsymmetricSecretKey()}
	dev := testKeeper{hive: "dev", sk: paseto.NewV4AsymmetricSecretKey()}
	cfg := config.AuthConfig{
		Enabled: true, Mode: "apikey",
		APIKeys: []config.APIKeyConf{{Key: "alice-key", Name: "alice"}},
		Hived: config.HivedAuthConfig{Hives: []config.HivedHive{
			{Name: "prod", Keys: []string{prod.sk.Public().ExportHex()}},
			{Name: "dev", Keys: []string{dev.sk.Public().ExportHex()}},
		}},
	}
	mw, _, err := vibedauth.Build(cfg, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	h, _ := newJobsRouter(t, true)
	return mw(vibedauth.RoleMiddleware(nil, nil)(h)), prod, dev
}

func bearer(t *testing.T, h http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// The Keeper creates, watches, stops and deletes only its own jobs, and the
// job's owner shows the hive.
func TestKeeperTokensOverHTTP(t *testing.T) {
	h, prod, dev := keeperRouter(t)
	run1 := prod.runToken(t, "c1", "run-1", nil)

	rec := bearer(t, h, http.MethodPost, "/v1/jobs", run1, createBody)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	if j := decodeJob(t, rec); j.Owner == nil || *j.Owner != "hived:prod" {
		t.Fatalf("owner %v, want hived:prod", j.Owner)
	}
	if rec := bearer(t, h, http.MethodGet, "/v1/capabilities", run1, ""); rec.Code != http.StatusOK {
		t.Errorf("capabilities: %d", rec.Code)
	}
	if rec := bearer(t, h, http.MethodGet, "/v1/jobs/cell-1", run1, ""); rec.Code != http.StatusOK {
		t.Errorf("get own job: %d", rec.Code)
	}

	// Another Run of the same hive, another hive and an API-key user don't
	// see it.
	for name, tok := range map[string]string{
		"run-2 of prod": prod.runToken(t, "c1", "run-2", nil),
		"dev":           dev.runToken(t, "c1", "run-1", nil),
		"alice":         "alice-key",
	} {
		if rec := bearer(t, h, http.MethodGet, "/v1/jobs/cell-1", tok, ""); rec.Code != http.StatusNotFound {
			t.Errorf("%s gets it: %d", name, rec.Code)
		}
		if rec := bearer(t, h, http.MethodPost, "/v1/jobs/cell-1/stop", tok, ""); rec.Code != http.StatusNotFound {
			t.Errorf("%s stops it: %d", name, rec.Code)
		}
		if rec := bearer(t, h, http.MethodDelete, "/v1/jobs/cell-1", tok, ""); rec.Code != http.StatusNotFound {
			t.Errorf("%s deletes it: %d", name, rec.Code)
		}
		rec := bearer(t, h, http.MethodGet, "/v1/jobs", tok, "")
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "cell-1") {
			t.Errorf("%s lists it: %d %s", name, rec.Code, rec.Body.String())
		}
	}

	// A dev token can't take the name of prod's job either: it conflicts
	// rather than returning prod's job.
	if rec := bearer(t, h, http.MethodPost, "/v1/jobs", dev.runToken(t, "c1", "run-1", nil), createBody); rec.Code != http.StatusConflict {
		t.Errorf("dev creates over prod's job: %d", rec.Code)
	}

	// The Keeper can't use anything but the jobs API.
	if rec := bearer(t, h, http.MethodGet, "/v1/apps", run1, ""); rec.Code != http.StatusForbidden {
		t.Errorf("apps with a Keeper token: %d, want 403", rec.Code)
	}

	if rec := bearer(t, h, http.MethodPost, "/v1/jobs/cell-1/stop", run1, ""); rec.Code != http.StatusAccepted {
		t.Errorf("stop: %d %s", rec.Code, rec.Body.String())
	}
	if rec := bearer(t, h, http.MethodDelete, "/v1/jobs/cell-1", run1, ""); rec.Code != http.StatusNoContent {
		t.Errorf("delete: %d %s", rec.Code, rec.Body.String())
	}
}

func TestKeeperTokensThatAreRefusedOverHTTP(t *testing.T) {
	h, prod, _ := keeperRouter(t)
	stranger := testKeeper{hive: "prod", sk: paseto.NewV4AsymmetricSecretKey()}
	past := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	for name, tok := range map[string]string{
		"for routeD":   prod.runToken(t, "c1", "run-1", map[string]any{"aud": "routed"}),
		"for mindD":    prod.runToken(t, "c1", "run-1", map[string]any{"iss": "mindd"}),
		"expired":      prod.runToken(t, "c1", "run-1", map[string]any{"nbf": past, "exp": past}),
		"unknown key":  stranger.runToken(t, "c1", "run-1", nil),
		"bootstrap":    prod.runToken(t, "c1", "run-1", map[string]any{"use": "bootstrap"}),
		"claims dev":   prod.runToken(t, "c1", "run-1", map[string]any{"hive": "dev"}),
		"not a PASETO": "v4.public.garbage",
		"no token":     "",
	} {
		if rec := bearer(t, h, http.MethodGet, "/v1/jobs", tok, ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: %d, want 401", name, rec.Code)
		}
	}
}
