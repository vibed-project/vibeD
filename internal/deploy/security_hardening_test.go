package deploy

import (
	"context"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/vibed-project/vibeD/internal/authz"
	"github.com/vibed-project/vibeD/pkg/api"
	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// An app with no recorded owner (created while auth was off, or a legacy row)
// must not be claimable by the first authenticated user who guesses its name.
func TestDeploy_OwnerlessAppNotClaimableByAuthenticatedUser(t *testing.T) {
	legacy := &vibedv1.VibedApp{
		ObjectMeta: metav1.ObjectMeta{Name: "legacy", Namespace: "vibed-apps"},
		Spec:       vibedv1.VibedAppSpec{Owner: ""},
	}
	s := newScheme(t)
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(legacy).WithStatusSubresource(&vibedv1.VibedApp{}).Build()
	svc := newService(c, newFakeStore())

	_, err := svc.Deploy(context.Background(), Request{Name: "legacy", Owner: "mallory@example.com", Tarball: staticSource(t)})
	if !authz.IsDenied(err) {
		t.Fatalf("err = %v, want an authorization denial", err)
	}
}

// Rollback and share-link management must consult the Authorizer with their
// own actions, not ride on the app.get read check.
func TestRollbackAndShare_ConsultTheirOwnActions(t *testing.T) {
	s := newScheme(t)
	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(&vibedv1.VibedApp{}).Build()
	svc := newService(c, newFakeStore())
	svc.ShareLinks = newFakeShareLinkStore()

	markReady(c, "shop", "vibed-apps", 20*time.Millisecond)
	if _, err := svc.Deploy(context.Background(), Request{Name: "shop", Owner: "alice@example.com", Tarball: staticSource(t)}); err != nil {
		t.Fatalf("deploy: %v", err)
	}

	// A policy that lets the caller read the app but nothing else.
	svc.Authz = authzFunc(func(_ context.Context, r authz.Request) error {
		if r.Action == authz.ActionAppGet {
			return nil
		}
		return &authz.DeniedError{Action: r.Action, Reason: "read-only"}
	})

	if _, err := svc.Rollback(context.Background(), "alice@example.com", "shop", 1); !authz.IsDenied(err) {
		t.Errorf("Rollback err = %v, want denial for app.rollback", err)
	}
	if _, err := svc.CreateShareLink(context.Background(), "alice@example.com", "shop", "", 0); !authz.IsDenied(err) {
		t.Errorf("CreateShareLink err = %v, want denial for app.share", err)
	}
	if _, err := svc.ListShareLinks(context.Background(), "alice@example.com", "shop", 0, 0); !authz.IsDenied(err) {
		t.Errorf("ListShareLinks err = %v, want denial for app.share", err)
	}
}

// A share link minted for a previous app of the same name (whose best-effort
// revoke on delete was missed) must neither resolve to the new app nor show up
// in the new owner's list.
func TestShareLink_FromPreviousAppOfSameNameIsDead(t *testing.T) {
	created := time.Now().Add(-time.Minute).Truncate(time.Second)
	app := &vibedv1.VibedApp{
		ObjectMeta: metav1.ObjectMeta{Name: "shop", Namespace: "vibed-apps", CreationTimestamp: metav1.NewTime(created)},
		Spec:       vibedv1.VibedAppSpec{Owner: "bob@example.com"},
	}
	s := newScheme(t)
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(app).WithStatusSubresource(&vibedv1.VibedApp{}).Build()
	svc := newService(c, newFakeStore())
	links := newFakeShareLinkStore()
	svc.ShareLinks = links

	_ = links.CreateShareLink(context.Background(), &api.ShareLink{
		Token: "old", ArtifactID: "shop", CreatedBy: "alice@example.com", CreatedAt: created.Add(-time.Hour),
	}, "")
	_ = links.CreateShareLink(context.Background(), &api.ShareLink{
		Token: "new", ArtifactID: "shop", CreatedBy: "bob@example.com", CreatedAt: created.Add(time.Second),
	}, "")

	if _, err := svc.ResolveShareLink(context.Background(), "old", ""); err == nil {
		t.Error("a link from the previous app resolved to the new app")
	}
	if _, err := svc.ResolveShareLink(context.Background(), "new", ""); err != nil {
		t.Errorf("current app's link: %v", err)
	}
	got, err := svc.ListShareLinks(context.Background(), "bob@example.com", "shop", 0, 0)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(got) != 1 || got[0].Token != "new" {
		t.Errorf("list = %+v, want only the current app's link", got)
	}
}
