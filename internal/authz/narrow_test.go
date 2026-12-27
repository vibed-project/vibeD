package authz

import (
	"context"
	"testing"
)

type replacing struct{}

func (replacing) Authorize(context.Context, Request) error { return nil }

type narrowingAllowAll struct{ replacing }

func (narrowingAllowAll) Narrows() bool { return true }

type narrowingDenyAll struct{}

func (narrowingDenyAll) Narrows() bool { return true }
func (narrowingDenyAll) Authorize(_ context.Context, r Request) error {
	return &DeniedError{Action: r.Action}
}

func TestReplaces(t *testing.T) {
	if Replaces(nil) || !Replaces(replacing{}) || Replaces(narrowingAllowAll{}) {
		t.Fatal("Replaces")
	}
}

func TestAuthorizeAdmin(t *testing.T) {
	ctx := context.Background()
	user := Request{Role: "user", Action: ActionUserManage}
	admin := Request{Role: "admin", Action: ActionUserManage}
	for name, tc := range map[string]struct {
		a           Authorizer
		user, admin bool
	}{
		"built-in":            {nil, false, true},
		"replacing allow-all": {replacing{}, true, true},
		"narrowing allow-all": {narrowingAllowAll{}, false, true},
		"narrowing deny-all":  {narrowingDenyAll{}, false, false},
	} {
		if got := AuthorizeAdmin(ctx, tc.a, user) == nil; got != tc.user {
			t.Errorf("%s: user allowed=%v", name, got)
		}
		if got := AuthorizeAdmin(ctx, tc.a, admin) == nil; got != tc.admin {
			t.Errorf("%s: admin allowed=%v", name, got)
		}
	}
}
