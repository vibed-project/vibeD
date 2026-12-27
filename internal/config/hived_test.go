package config

import (
	"strings"
	"testing"
)

func TestValidateHived(t *testing.T) {
	key := strings.Repeat("ab", 32)
	ok := func(mut func(*Config)) error {
		cfg := Default()
		cfg.Auth.Enabled = true
		cfg.Auth.Mode = "hived"
		cfg.Auth.Hived.Hives = []HivedHive{{Name: "prod", Keys: []string{key}}}
		mut(cfg)
		return validate(cfg)
	}
	if err := ok(func(*Config) {}); err != nil {
		t.Fatalf("mode hived: %v", err)
	}
	if err := ok(func(c *Config) {
		c.Auth.Mode = "oidc"
		c.Auth.OIDC.Issuer, c.Auth.OIDC.Audience = "https://idp", "vibed"
	}); err != nil {
		t.Fatalf("hived next to oidc: %v", err)
	}
	for name, mut := range map[string]func(*Config){
		"mode hived without hives": func(c *Config) { c.Auth.Hived.Hives = nil },
		"no keys":                  func(c *Config) { c.Auth.Hived.Hives[0].Keys = nil },
		"no name":                  func(c *Config) { c.Auth.Hived.Hives[0].Name = "" },
		"bad name":                 func(c *Config) { c.Auth.Hived.Hives[0].Name = "a/b" },
		"hive twice":               func(c *Config) { c.Auth.Hived.Hives = append(c.Auth.Hived.Hives, c.Auth.Hived.Hives[0]) },
		"negative refresh":         func(c *Config) { c.Auth.Hived.Hives[0].KeysRefresh = -1 },
		"auth disabled":            func(c *Config) { c.Auth.Enabled = false; c.Auth.DevInsecure = true },
	} {
		if err := ok(mut); err == nil {
			t.Errorf("%s: valid", name)
		}
	}
}

// Without auth.hived the validation is unchanged.
func TestValidateWithoutHived(t *testing.T) {
	cfg := Default()
	if (HivedAuthConfig{}).Enabled() {
		t.Fatal("an empty auth.hived is enabled")
	}
	if err := validate(cfg); err != nil {
		t.Fatalf("defaults: %v", err)
	}
}
