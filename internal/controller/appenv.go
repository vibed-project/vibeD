package controller

import (
	"github.com/vibed-project/vibeD/internal/egresscreds"
	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// appEnv is the environment the app's process gets: spec.runtime.env plus,
// for each egress credential with a PlaceholderEnv, that variable set to an
// opaque placeholder. The placeholder overrides a same-named runtime env var,
// so a variable bound to an egress credential never carries a real secret in
// the sandbox (the gateway adds the real one on the wire).
func appEnv(app *vibedv1.VibedApp) []vibedv1.EnvVar {
	placeholders := map[string]string{}
	var order []string
	for _, c := range app.Spec.Egress.Credentials {
		if c.PlaceholderEnv == "" {
			continue
		}
		if _, dup := placeholders[c.PlaceholderEnv]; !dup {
			order = append(order, c.PlaceholderEnv)
		}
		placeholders[c.PlaceholderEnv] = egresscreds.Placeholder(c.Name)
	}
	out := make([]vibedv1.EnvVar, 0, len(app.Spec.Runtime.Env)+len(order))
	for _, e := range app.Spec.Runtime.Env {
		if _, overridden := placeholders[e.Name]; overridden {
			continue
		}
		out = append(out, e)
	}
	for _, name := range order {
		out = append(out, vibedv1.EnvVar{Name: name, Value: placeholders[name]})
	}
	return out
}
