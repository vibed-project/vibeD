package deploy

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/vibed-project/vibeD/internal/authz"
	"github.com/vibed-project/vibeD/internal/authz/authzen"
	"github.com/vibed-project/vibeD/internal/config"
	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// narrowing is a narrowing Authorizer (like the PDP) with a fixed rule.
type narrowing struct {
	allow func(authz.Request) bool
	asked *int
}

func (n narrowing) Narrows() bool { return true }

func (n narrowing) Authorize(_ context.Context, req authz.Request) error {
	if n.asked != nil {
		*n.asked++
	}
	if n.allow(req) {
		return nil
	}
	return &authz.DeniedError{Action: req.Action, Reason: "narrowed"}
}

func twoApps(t *testing.T) *Service {
	t.Helper()
	c := fake.NewClientBuilder().WithScheme(newScheme(t)).WithStatusSubresource(&vibedv1.VibedApp{}).
		WithObjects(
			&vibedv1.VibedApp{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "vibed-apps",
				Labels: map[string]string{vibedv1.LabelOwner: "alice"}}, Spec: vibedv1.VibedAppSpec{Owner: "alice"}},
			&vibedv1.VibedApp{ObjectMeta: metav1.ObjectMeta{Name: "b", Namespace: "vibed-apps",
				Labels: map[string]string{vibedv1.LabelOwner: "bob"}}, Spec: vibedv1.VibedAppSpec{Owner: "bob"}},
		).Build()
	return newService(c, newFakeStore())
}

// A narrowing Authorizer that allows everything still can't widen the
// built-in owner checks.
func TestANarrowingAuthorizerCantWiden(t *testing.T) {
	svc := twoApps(t)
	svc.Authz = narrowing{allow: func(authz.Request) bool { return true }}
	ctx := context.Background()
	if _, err := svc.Get(ctx, "carol", "a"); !errors.Is(err, ErrNotFound) {
		t.Errorf("carol reads alice's app: %v", err)
	}
	if err := svc.Delete(ctx, "carol", "a"); err == nil {
		t.Error("carol deletes alice's app")
	}
	if list, total, err := svc.List(ctx, "alice", 0, 0); err != nil || total != 1 || list[0].Name != "a" {
		t.Errorf("alice lists %v (%d, %v), want only her own", appNames(list), total, err)
	}
	// A redeploy by another user stays denied, whatever the authorizer says.
	if _, err := svc.Deploy(ctx, Request{Name: "a", Owner: "mallory", Tarball: staticSource(t)}); !authz.IsDenied(err) {
		t.Errorf("mallory redeploys alice's app: %v", err)
	}
}

// It can deny what the owner checks allow.
func TestANarrowingAuthorizerDenies(t *testing.T) {
	svc := twoApps(t)
	asked := 0
	svc.Authz = narrowing{asked: &asked, allow: func(r authz.Request) bool {
		return r.Action == authz.ActionAppGet && r.Resource.ID != "a"
	}}
	ctx := context.Background()
	if _, err := svc.Get(ctx, "alice", "a"); !errors.Is(err, ErrNotFound) {
		t.Errorf("alice reads her app the PDP denies: %v", err)
	}
	if list, total, _ := svc.List(ctx, "alice", 0, 0); total != 0 {
		t.Errorf("alice lists %v", appNames(list))
	}
	if _, err := svc.Get(ctx, "bob", "b"); err != nil {
		t.Errorf("bob reads his app: %v", err)
	}
	if err := svc.Delete(ctx, "bob", "b"); !authz.IsDenied(err) {
		t.Errorf("bob deletes his app against the PDP: %v", err)
	}
	if _, err := svc.Deploy(ctx, Request{Name: "new", Owner: "bob", Tarball: staticSource(t)}); !authz.IsDenied(err) {
		t.Errorf("a new deploy the PDP denies: %v", err)
	}
	if asked == 0 {
		t.Error("the authorizer was never asked")
	}
}

// With the real AuthZEN client: a PDP denies a deploy the owner check
// allows, and an unreachable PDP denies everything.
func TestPDPDeniesADeploy(t *testing.T) {
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	pdp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"decision":false,"context":{"reason_user":"outside the change window"}}`)
	}))
	defer pdp.Close()
	p, err := authzen.New(config.PDPConfig{URL: pdp.URL, Timeout: time.Second}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	svc := twoApps(t)
	svc.Authz = p
	_, err = svc.Deploy(context.Background(), Request{Name: "new", Owner: "bob", Tarball: staticSource(t)})
	if !authz.IsDenied(err) {
		t.Fatalf("deploy: %v, want denied", err)
	}

	pdp.Close()
	if _, err := svc.Get(context.Background(), "bob", "b"); !errors.Is(err, ErrNotFound) {
		t.Errorf("read with the PDP down: %v, want not found", err)
	}
	if _, err := svc.Deploy(context.Background(), Request{Name: "new2", Owner: "bob", Tarball: staticSource(t)}); !authz.IsDenied(err) {
		t.Errorf("deploy with the PDP down: %v, want denied", err)
	}
}
