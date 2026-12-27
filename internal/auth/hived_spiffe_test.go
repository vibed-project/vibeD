package auth

import (
	"net/http"
	"testing"

	"github.com/vibed-project/vibeD/internal/config"
)

// auth.hived and auth.spiffe.jwt together: each token goes to its own
// verifier, and neither one widens the other.
func TestHivedAndSPIFFETogether(t *testing.T) {
	e := newSPIFFEEnv(t)
	k := newKeeper("prod")
	cfg := config.AuthConfig{Enabled: true, Mode: "apikey", Hived: trust(k), SPIFFE: spiffeCfg(),
		APIKeys: []config.APIKeyConf{{Key: "alice-key", Name: "alice"}}}
	mw, _, err := Build(cfg, nil, quiet, WithSPIFFE(e.sp))
	if err != nil {
		t.Fatal(err)
	}
	h := mw(RoleMiddleware(nil, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(UserIDFromContext(r.Context()) + " " + RoleFromContext(r.Context())))
	})))

	for _, tc := range []struct{ name, path, token, want string }{
		{"Keeper token", "/v1/jobs", k.token(t, nil), "hived:prod user"},
		{"JWT-SVID", "/v1/apps", e.jwt.sign(t, nil), ciID + " admin"},
		{"API key", "/v1/apps", "alice-key", "apikey-alice user"},
	} {
		if rec := do(h, http.MethodGet, tc.path, tc.token); rec.Code != http.StatusOK || rec.Body.String() != tc.want {
			t.Errorf("%s: %d %q, want %q", tc.name, rec.Code, rec.Body.String(), tc.want)
		}
	}
	// A Keeper token stays confined to the jobs API with SPIFFE on.
	if rec := do(h, http.MethodGet, "/v1/apps", k.token(t, nil)); rec.Code != http.StatusForbidden {
		t.Errorf("Keeper token on /v1/apps: %d, want 403", rec.Code)
	}
	// A JWT-SVID signed by an untrusted key doesn't fall through to the
	// Keeper or API key verifier.
	if rec := do(h, http.MethodGet, "/v1/apps", newJWTAuthority("k1").sign(t, nil)); rec.Code != http.StatusUnauthorized {
		t.Errorf("untrusted JWT-SVID: %d, want 401", rec.Code)
	}
}
