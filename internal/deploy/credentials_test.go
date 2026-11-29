package deploy

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/vibed-project/vibeD/internal/egresscreds"
	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

func credReq(t *testing.T, name string, creds ...vibedv1.EgressCredential) Request {
	return Request{
		Name: name, Owner: "alice@example.com",
		Tarball:      bytes.NewReader(gzTarball(t, map[string]string{"index.html": "<h1>x</h1>"})),
		AllowedHosts: []string{"api.openai.com"},
		Credentials:  creds,
	}
}

var goodCred = vibedv1.EgressCredential{
	Name: "openai", Host: "api.openai.com", Header: "Authorization", Format: "Bearer {{value}}",
	ValueFrom: "file:/etc/vibed/egress-secrets/openai", PlaceholderEnv: "OPENAI_API_KEY",
}

func TestDeployEgressCredentials(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientBuilder().WithScheme(newScheme(t)).WithStatusSubresource(&vibedv1.VibedApp{}).Build()
	store := newFakeStore()

	// Default policy (feature off): any credential is refused, nothing stored.
	svc := newService(c, store)
	if _, err := svc.Deploy(ctx, credReq(t, "off", goodCred)); !errors.Is(err, ErrInvalidCredentials) || !errors.Is(err, egresscreds.ErrDisabled) {
		t.Fatalf("disabled policy: err = %v", err)
	}
	if store.puts() != 0 {
		t.Fatal("a refused deploy must not store the tarball")
	}

	svc.EgressCredentials = egresscreds.Policy{
		Enabled:     true,
		AllowedRefs: []string{"file:/etc/vibed/egress-secrets/"},
		HasScheme:   func(s string) bool { return s == "file" },
	}
	bad := goodCred
	bad.ValueFrom = "file:/var/run/secrets/kubernetes.io/serviceaccount/token"
	if _, err := svc.Deploy(ctx, credReq(t, "bad", bad)); !errors.Is(err, egresscreds.ErrRefDenied) {
		t.Fatalf("disallowed ref: err = %v", err)
	}

	markReady(c, "good", "vibed-apps", 30*time.Millisecond)
	if _, err := svc.Deploy(ctx, credReq(t, "good", goodCred)); err != nil {
		t.Fatalf("valid credential: %v", err)
	}
	var app vibedv1.VibedApp
	if err := c.Get(ctx, types.NamespacedName{Namespace: "vibed-apps", Name: "good"}, &app); err != nil {
		t.Fatal(err)
	}
	if len(app.Spec.Egress.Credentials) != 1 || app.Spec.Egress.Credentials[0] != goodCred {
		t.Fatalf("credentials not on the spec: %+v", app.Spec.Egress.Credentials)
	}
}
