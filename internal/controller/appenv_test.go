package controller

import (
	"testing"

	"github.com/vibed-project/vibeD/internal/egresscreds"
	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

func TestAppEnvPlaceholders(t *testing.T) {
	app := &vibedv1.VibedApp{Spec: vibedv1.VibedAppSpec{
		Runtime: vibedv1.Runtime{Env: []vibedv1.EnvVar{
			{Name: "PORT", Value: "8080"},
			{Name: "OPENAI_API_KEY", Value: "sk-real-secret-the-user-pasted"},
		}},
		Egress: vibedv1.Egress{Credentials: []vibedv1.EgressCredential{
			{Name: "openai", Host: "api.openai.com", Header: "Authorization", ValueFrom: "file:/x", PlaceholderEnv: "OPENAI_API_KEY"},
			{Name: "other", Host: "api.example.com", Header: "X-Key", ValueFrom: "file:/y"}, // no placeholder
		}},
	}}
	got := map[string]string{}
	for _, e := range appEnv(app) {
		if _, dup := got[e.Name]; dup {
			t.Fatalf("duplicate env %s", e.Name)
		}
		got[e.Name] = e.Value
	}
	if got["PORT"] != "8080" {
		t.Fatalf("runtime env lost: %v", got)
	}
	if got["OPENAI_API_KEY"] != egresscreds.Placeholder("openai") {
		t.Fatalf("placeholder must override the runtime value, got %q", got["OPENAI_API_KEY"])
	}
	if len(got) != 2 {
		t.Fatalf("unexpected env: %v", got)
	}
	// No credentials: env unchanged.
	plain := &vibedv1.VibedApp{Spec: vibedv1.VibedAppSpec{Runtime: vibedv1.Runtime{Env: []vibedv1.EnvVar{{Name: "A", Value: "1"}}}}}
	if e := appEnv(plain); len(e) != 1 || e[0].Value != "1" {
		t.Fatalf("appEnv without credentials = %v", e)
	}
}
