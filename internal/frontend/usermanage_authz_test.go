package frontend

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	vibedauth "github.com/vibed-project/vibeD/internal/auth"
	"github.com/vibed-project/vibeD/internal/authz"
	"github.com/vibed-project/vibeD/internal/store"
	"github.com/vibed-project/vibeD/pkg/api"
)

// userMgmtStore answers the reads the user/department handlers make.
type userMgmtStore struct{ store.UserStore }

func (userMgmtStore) ListUsers(context.Context, string, int, int) ([]api.User, error) {
	return []api.User{{ID: "bob"}}, nil
}
func (userMgmtStore) GetUser(_ context.Context, id string) (*api.User, error) {
	return &api.User{ID: id}, nil
}
func (userMgmtStore) ListDepartments(context.Context, int, int) ([]api.Department, error) {
	return nil, nil
}
func (userMgmtStore) GetDepartment(_ context.Context, id string) (*api.Department, error) {
	return &api.Department{ID: id}, nil
}

type fakeAuthorizer struct {
	allow bool
	got   []authz.Request
}

func (a *fakeAuthorizer) Authorize(_ context.Context, req authz.Request) error {
	a.got = append(a.got, req)
	if a.allow {
		return nil
	}
	return &authz.DeniedError{Action: req.Action}
}

func asCaller(r *http.Request, id, role string) *http.Request {
	ctx := vibedauth.WithUserID(r.Context(), id)
	if role != "" {
		ctx = vibedauth.WithRole(ctx, role)
	}
	return r.WithContext(ctx)
}

// User and department management is ActionUserManage: admin-only by default,
// and decided by a registered Authorizer when there is one.
func TestUserManagement_UsesAuthorizer(t *testing.T) {
	st := userMgmtStore{}
	routes := []struct {
		name    string
		handler func(authz.Authorizer) http.HandlerFunc
		path    string
		kind    string
		id      string
	}{
		{"list users", func(a authz.Authorizer) http.HandlerFunc { return handleUsers(st, a) }, "/api/users", "user", ""},
		{"get other user", func(a authz.Authorizer) http.HandlerFunc { return handleUserDetail(st, a) }, "/api/users/carol", "user", "carol"},
		{"list departments", func(a authz.Authorizer) http.HandlerFunc { return handleDepartments(st, nil, a) }, "/api/departments", "department", ""},
		{"get department", func(a authz.Authorizer) http.HandlerFunc { return handleDepartmentDetail(st, nil, a) }, "/api/departments/d1", "department", "d1"},
	}
	for _, rt := range routes {
		t.Run(rt.name, func(t *testing.T) {
			do := func(a authz.Authorizer, role string) int {
				rec := httptest.NewRecorder()
				rt.handler(a).ServeHTTP(rec, asCaller(httptest.NewRequest(http.MethodGet, rt.path, nil), "bob", role))
				return rec.Code
			}

			// Default (no Authorizer): admin-only, unchanged.
			if code := do(nil, "admin"); code != http.StatusOK {
				t.Errorf("default, admin: got %d, want 200", code)
			}
			if code := do(nil, "user"); code == http.StatusOK {
				t.Errorf("default, non-admin: got 200, want a refusal")
			}

			// A registered Authorizer may grant a non-admin...
			grant := &fakeAuthorizer{allow: true}
			if code := do(grant, "user"); code != http.StatusOK {
				t.Errorf("authorizer grants non-admin: got %d, want 200", code)
			}
			if len(grant.got) == 0 {
				t.Fatal("authorizer was not consulted")
			}
			got := grant.got[0]
			if got.Action != authz.ActionUserManage || got.Subject != "bob" || got.Role != "user" ||
				got.Resource.Kind != rt.kind || got.Resource.ID != rt.id {
				t.Errorf("authorizer request = %+v, want %s on %s/%q by bob", got, authz.ActionUserManage, rt.kind, rt.id)
			}
			// ...or deny an admin.
			if code := do(&fakeAuthorizer{}, "admin"); code == http.StatusOK {
				t.Errorf("authorizer denies admin: got 200, want a refusal")
			}
		})
	}
}

// Reading your own user record is not user management: it stays allowed even
// when the Authorizer denies user.manage.
func TestUserDetail_SelfReadNeedsNoGrant(t *testing.T) {
	rec := httptest.NewRecorder()
	req := asCaller(httptest.NewRequest(http.MethodGet, "/api/users/bob", nil), "bob", "user")
	handleUserDetail(userMgmtStore{}, &fakeAuthorizer{}).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("self read: got %d, want 200", rec.Code)
	}
}
