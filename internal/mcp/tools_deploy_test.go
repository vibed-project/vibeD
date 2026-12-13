package mcp

import (
	"strings"
	"testing"
)

// Inputs the server cannot honour are not in the schema; a client that still
// sends one gets an error naming it instead of having it silently dropped.
func TestDeployRejectsUnsupportedInputs(t *testing.T) {
	cs := newSession(t, liveService(t))
	files := map[string]any{"index.html": "<h1>hi</h1>"}
	for _, field := range []string{"secret_refs", "language", "target", "port"} {
		var v any = "x"
		switch field {
		case "secret_refs":
			v = map[string]any{"DB_PASSWORD": "creds:password"}
		case "port":
			v = 8080
		}
		msg := callToolExpectError(t, cs, "deploy_artifact", map[string]any{"name": "app", "files": files, field: v})
		if !strings.Contains(msg, field) {
			t.Errorf("deploy_artifact with %s: error = %q, want it to name the field", field, msg)
		}
	}
	msg := callToolExpectError(t, cs, "update_artifact", map[string]any{
		"artifact_id": "app", "files": files, "secret_refs": map[string]any{"A": "s:k"},
	})
	if !strings.Contains(msg, "secret_refs") {
		t.Errorf("update_artifact with secret_refs: error = %q, want it to name the field", msg)
	}
}
