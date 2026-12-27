// Package authz is the per-action authorization seam.
//
// The core's built-in authorization is a binary role (admin|user) plus owner
// equality and a shared-with read list, enforced inline in the orchestrator and
// deploy service. That is sufficient for single-user and small-team use but
// cannot express scoped, fine-grained permissions (who may deploy/delete/
// rollback/share/administer, per team or namespace).
//
// An Authorizer, when registered, REPLACES the inline owner/admin decision at
// the artifact chokepoints: it is consulted for each action on each resource and
// may allow access the inline check would deny (e.g. a teammate) or deny access
// it would allow. It likewise decides the admin actions (ActionUserManage,
// ActionAuditRead) via AuthorizeAdmin, which falls back to admin-only. The core installs no Authorizer, so behavior is unchanged
// until an out-of-tree module (e.g. a role-based authorizer) registers one.
package authz

import (
	"context"
	"sync"
)

// Action identifies the operation being authorized. Values are stable strings
// so an Authorizer (and audit records) can key on them.
type Action string

const (
	ActionAppGet      Action = "app.get"      // read a single app
	ActionAppList     Action = "app.list"     // list apps
	ActionAppDeploy   Action = "app.deploy"   // create or redeploy
	ActionAppDelete   Action = "app.delete"   // delete
	ActionAppRollback Action = "app.rollback" // roll back to a prior version
	ActionAppSuspend  Action = "app.suspend"  // suspend/resume
	ActionAppShare    Action = "app.share"    // share/unshare, manage share links
	ActionUserManage  Action = "user.manage"  // manage users/departments
	ActionAuditRead   Action = "audit.read"   // read the audit trail
	ActionJobGet      Action = "job.get"      // read a job or list jobs
	ActionJobCreate   Action = "job.create"   // create a job
	ActionJobStop     Action = "job.stop"     // stop a job
	ActionJobDelete   Action = "job.delete"   // delete a job
)

// Resource describes the object an action targets. For app actions it is the
// artifact/VibedApp; ID is empty for collection actions such as list.
type Resource struct {
	Kind       string   // "app", or for admin actions "user" | "department" | "audit"
	ID         string   // artifact/app/user/department id ("" for list)
	Owner      string   // owning user id
	Namespace  string   // tenant/team namespace the resource lives in
	Department string   // department label, when known (deploy path)
	SharedWith []string // user ids granted read via sharing
}

// Request is a single authorization question: may Subject (whose core Role is
// carried for backward-compatible admin handling) perform Action on Resource?
type Request struct {
	Subject  string // caller user id ("" when unauthenticated)
	Role     string // caller's core role, e.g. "admin" | "user"
	Action   Action
	Resource Resource
}

// Authorizer decides a single Request. A nil return allows the action; a
// non-nil error denies it. Implementations should return *DeniedError (or any
// error whose Forbidden() reports true) so the API maps the denial to 403.
type Authorizer interface {
	Authorize(ctx context.Context, req Request) error
}

// Narrower is an optional interface for an Authorizer that only narrows: the
// built-in owner/admin checks stay in force and the Authorizer is asked in
// addition, so it can deny what they allow but never allow what they deny.
// A central PDP (ADR-0003, C.11) is one. An Authorizer that does not
// implement it, or reports false, replaces the built-in checks, as before.
type Narrower interface {
	Narrows() bool
}

// Replaces reports whether a replaces the built-in checks: it is set and does
// not narrow. Call sites keep their built-in rule unless Replaces(a), and ask
// a (when set) on top of it.
func Replaces(a Authorizer) bool {
	if a == nil {
		return false
	}
	n, ok := a.(Narrower)
	return !ok || !n.Narrows()
}

// AuthorizeAdmin decides an administrative action (ActionUserManage,
// ActionAuditRead). When an Authorizer that replaces the built-in checks is
// registered it decides, exactly as it does for app actions; otherwise the
// built-in rule applies, only the admin role is allowed, and a narrowing
// Authorizer is asked in addition. A denial is a *DeniedError (IsDenied
// reports true).
func AuthorizeAdmin(ctx context.Context, a Authorizer, req Request) error {
	if Replaces(a) {
		return a.Authorize(ctx, req)
	}
	if req.Role != "admin" {
		return &DeniedError{Action: req.Action, Reason: "admin role required"}
	}
	if a != nil {
		return a.Authorize(ctx, req)
	}
	return nil
}

// DeniedError marks an authorization denial. The API detects it via Forbidden()
// (mirroring policy's PolicyDenied() / quota's QuotaExceeded()) and returns 403.
// Reason should name the missing permission for the audit record.
type DeniedError struct {
	Action Action
	Reason string
}

func (e *DeniedError) Error() string {
	if e.Reason != "" {
		return "authorization denied: " + string(e.Action) + ": " + e.Reason
	}
	return "authorization denied: " + string(e.Action)
}

// Forbidden reports that this error is an authorization denial (→ HTTP 403).
func (e *DeniedError) Forbidden() bool { return true }

// IsDenied reports whether err is (or wraps) an authorization denial.
func IsDenied(err error) bool {
	type forbidden interface{ Forbidden() bool }
	for err != nil {
		if f, ok := err.(forbidden); ok && f.Forbidden() {
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

// --- registry ---------------------------------------------------------------

// Deps is what an Authorizer factory receives; Options is a generic settings bag.
type Deps struct {
	Options map[string]string
}

// Factory builds the process Authorizer. There is at most one.
type Factory func(Deps) (Authorizer, error)

var (
	mu      sync.Mutex
	factory Factory
)

// Register installs the authorizer factory. Called from an out-of-tree module's
// init(); it panics if one is already registered.
func Register(f Factory) {
	mu.Lock()
	defer mu.Unlock()
	if factory != nil {
		panic("authz: an authorizer factory is already registered")
	}
	factory = f
}

// Build returns the registered Authorizer, or nil when none is registered
// (meaning the core's built-in owner/admin checks stay in effect).
func Build(deps Deps) (Authorizer, error) {
	mu.Lock()
	f := factory
	mu.Unlock()
	if f != nil {
		return f(deps)
	}
	return nil, nil
}
