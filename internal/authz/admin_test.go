package authz

import (
	"context"
	"errors"
	"testing"
)

type recordingAuthorizer struct {
	got   []Request
	allow bool
}

func (a *recordingAuthorizer) Authorize(_ context.Context, req Request) error {
	a.got = append(a.got, req)
	if a.allow {
		return nil
	}
	return &DeniedError{Action: req.Action, Reason: "test"}
}

func TestAuthorizeAdmin_DefaultIsAdminOnly(t *testing.T) {
	ctx := context.Background()
	for _, action := range []Action{ActionUserManage, ActionAuditRead} {
		if err := AuthorizeAdmin(ctx, nil, Request{Subject: "root", Role: "admin", Action: action}); err != nil {
			t.Errorf("%s: admin denied: %v", action, err)
		}
		err := AuthorizeAdmin(ctx, nil, Request{Subject: "bob", Role: "user", Action: action})
		if !IsDenied(err) {
			t.Errorf("%s: non-admin got %v, want a denial", action, err)
		}
		var de *DeniedError
		if !errors.As(err, &de) || de.Action != action {
			t.Errorf("%s: denial %v does not name the action", action, err)
		}
	}
}

func TestAuthorizeAdmin_RegisteredAuthorizerDecides(t *testing.T) {
	ctx := context.Background()

	grant := &recordingAuthorizer{allow: true}
	req := Request{Subject: "bob", Role: "user", Action: ActionAuditRead, Resource: Resource{Kind: "audit"}}
	if err := AuthorizeAdmin(ctx, grant, req); err != nil {
		t.Errorf("authorizer granted, got %v", err)
	}
	if len(grant.got) != 1 || grant.got[0].Action != req.Action || grant.got[0].Subject != req.Subject || grant.got[0].Resource.Kind != "audit" {
		t.Errorf("authorizer saw %+v, want exactly %+v", grant.got, req)
	}

	deny := &recordingAuthorizer{}
	if err := AuthorizeAdmin(ctx, deny, Request{Subject: "root", Role: "admin", Action: ActionUserManage}); !IsDenied(err) {
		t.Errorf("authorizer denied an admin, got %v", err)
	}
}
