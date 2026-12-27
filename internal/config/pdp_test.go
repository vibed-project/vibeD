package config

import "testing"

func TestValidatePDP(t *testing.T) {
	for _, ok := range []PDPConfig{{}, {URL: "https://pdp.example/"}, {URL: "http://pdp.authz.svc:8080", CacheTTL: 5}} {
		if err := validatePDP(ok); err != nil {
			t.Errorf("%+v: %v", ok, err)
		}
	}
	for _, bad := range []PDPConfig{{URL: "pdp.example"}, {URL: "ftp://pdp"}, {URL: "https://pdp", Timeout: -1}, {URL: "https://pdp", CacheSize: -1}} {
		if err := validatePDP(bad); err == nil {
			t.Errorf("%+v: valid", bad)
		}
	}
	if Default().Authz.PDP.Enabled() {
		t.Error("a PDP is on by default")
	}
}
