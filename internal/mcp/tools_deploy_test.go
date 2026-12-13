package mcp

import (
	"context"
	"encoding/json"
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

// No container image is built per deploy, and a Dockerfile in the files is
// never built: the tool description must not tell agents otherwise.
func TestDeployFilesDescriptionMatchesNoBuild(t *testing.T) {
	cs := newSession(t, liveService(t))
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	for _, tool := range res.Tools {
		if tool.Name != "deploy_artifact" {
			continue
		}
		raw, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatalf("marshal schema: %v", err)
		}
		var schema struct {
			Properties map[string]struct {
				Description string `json:"description"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(raw, &schema); err != nil {
			t.Fatalf("unmarshal schema: %v", err)
		}
		desc := schema.Properties["files"].Description
		for _, stale := range []string{"customize the build", "is generated"} {
			if strings.Contains(desc, stale) {
				t.Errorf("files description still claims a container build (%q): %s", stale, desc)
			}
		}
		if !strings.Contains(desc, "Dockerfile is not built") {
			t.Errorf("files description should say a Dockerfile is not built: %s", desc)
		}
		return
	}
	t.Fatal("deploy_artifact not registered")
}

// TestVersionToolsDescribeSourceNotImage: rollback restores the stored source
// of a version, not an image (apps run on shared runtime templates), so the
// list_versions and rollback_artifact descriptions must not promise one.
func TestVersionToolsDescribeSourceNotImage(t *testing.T) {
	cs := newSession(t, liveService(t))
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	seen := 0
	for _, tool := range res.Tools {
		if tool.Name != "list_versions" && tool.Name != "rollback_artifact" {
			continue
		}
		seen++
		for _, stale := range []string{"image reference", "using the image"} {
			if strings.Contains(tool.Description, stale) {
				t.Errorf("%s description still mentions %q: %s", tool.Name, stale, tool.Description)
			}
		}
		if !strings.Contains(tool.Description, "source") {
			t.Errorf("%s description does not say it works on the stored source: %s", tool.Name, tool.Description)
		}
	}
	if seen != 2 {
		t.Fatalf("found %d of the 2 version tools", seen)
	}
}
