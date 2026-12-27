package config

import "testing"

func TestValidateSPIFFE(t *testing.T) {
	valid := func(mut func(*Config)) error {
		cfg := Default()
		cfg.Auth.Enabled = true
		cfg.Auth.APIKeys = []APIKeyConf{{Key: "k", Name: "n"}}
		cfg.Auth.SPIFFE = SPIFFEConfig{
			TrustDomain: "example.org",
			MTLS:        SPIFFEMTLSConfig{Addr: ":8443", AllowedIDs: []string{"spiffe://example.org/hived/prod/keeper"}},
			JWT:         SPIFFEJWTConfig{Audience: "vibed", Allowed: []SPIFFEPrincipal{{ID: "spiffe://example.org/ci", Role: "admin"}}},
		}
		mut(cfg)
		return validate(cfg)
	}
	if err := valid(func(*Config) {}); err != nil {
		t.Fatalf("mtls and jwt: %v", err)
	}
	if err := valid(func(c *Config) { c.Auth.SPIFFE.JWT = SPIFFEJWTConfig{} }); err != nil {
		t.Fatalf("mtls only: %v", err)
	}
	for name, mut := range map[string]func(*Config){
		"neither mtls nor jwt":   func(c *Config) { c.Auth.SPIFFE.MTLS, c.Auth.SPIFFE.JWT = SPIFFEMTLSConfig{}, SPIFFEJWTConfig{} },
		"no allowed peers":       func(c *Config) { c.Auth.SPIFFE.MTLS.AllowedIDs = nil },
		"peer of another domain": func(c *Config) { c.Auth.SPIFFE.MTLS.AllowedIDs = []string{"spiffe://other.org/x"} },
		"no allowed services":    func(c *Config) { c.Auth.SPIFFE.JWT.Allowed = nil },
		"service of another td":  func(c *Config) { c.Auth.SPIFFE.JWT.Allowed[0].ID = "spiffe://other.org/ci" },
		"bad role":               func(c *Config) { c.Auth.SPIFFE.JWT.Allowed[0].Role = "root" },
		"no trust domain":        func(c *Config) { c.Auth.SPIFFE.TrustDomain = "" },
		"auth disabled":          func(c *Config) { c.Auth.Enabled = false; c.Auth.DevInsecure = true },
	} {
		if err := valid(mut); err == nil {
			t.Errorf("%s: valid", name)
		}
	}
	if (SPIFFEConfig{}).Enabled() {
		t.Error("an empty auth.spiffe is enabled")
	}
	if err := validate(Default()); err != nil {
		t.Errorf("defaults: %v", err)
	}
}
