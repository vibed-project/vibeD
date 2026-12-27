package jobs

import (
	"context"
	"errors"
	"strings"
	"testing"

	vibedauth "github.com/vibed-project/vibeD/internal/auth"
	"github.com/vibed-project/vibeD/internal/authz"
	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

func runToken(hive, colony, run string, attempt int32) context.Context {
	return vibedauth.WithHivePrincipal(context.Background(), vibedauth.HivePrincipal{
		Hive: hive, Use: vibedauth.HivedUseRun, Subject: run, Colony: colony, Run: run, Attempt: attempt,
	})
}

func operatorToken(hive, colony string) context.Context {
	return vibedauth.WithHivePrincipal(context.Background(), vibedauth.HivePrincipal{
		Hive: hive, Use: vibedauth.HivedUseOperator, Subject: "op", Colony: colony, AllColonies: colony == "",
	})
}

// create makes a job as the hive's Keeper does: owner from the token.
func create(t *testing.T, s *Service, ctx context.Context, name string) *vibedv1.VibedJob {
	t.Helper()
	job, created, err := s.Create(ctx, vibedauth.UserIDFromContext(ctx), drone(name))
	if err != nil || !created {
		t.Fatalf("create %s: %v (created %v)", name, err, created)
	}
	return job
}

func TestKeeperJobsAreOwnedByTheHiveAndLabelledByRun(t *testing.T) {
	s := newService(t)
	a := &recordDetail{}
	s.Audit = a
	ctx := vibedauth.WithHivePrincipal(context.Background(), vibedauth.HivePrincipal{
		Hive: "prod", Use: vibedauth.HivedUseRun, Subject: "run-1", Colony: "c1", Run: "run-1", Attempt: 2,
		OnBehalfOf: "u-7", OnBehalfOfIss: "https://idp.example",
	})
	job := create(t, s, ctx, "hived-1")
	if job.Spec.Owner != "hived:prod" {
		t.Errorf("owner %q, want hived:prod", job.Spec.Owner)
	}
	for k, want := range map[string]string{
		vibedv1.LabelHivedHive: "prod", vibedv1.LabelHivedColony: "c1", vibedv1.LabelHivedRun: "run-1",
		vibedv1.LabelHivedAttempt: "2", "hived.dev/run": "r1",
	} {
		if got := job.Labels[k]; got != want {
			t.Errorf("label %s = %q, want %q", k, got, want)
		}
	}
	if !strings.Contains(a.detail, `colony=c1 run=run-1 attempt=2 on_behalf_of_iss="https://idp.example" on_behalf_of="u-7"`) {
		t.Errorf("audit detail %q lacks the Run", a.detail)
	}
	// Creating again with the same token returns the job.
	if _, created, err := s.Create(ctx, "hived:prod", drone("hived-1")); err != nil || created {
		t.Errorf("repeat create: created=%v err=%v", created, err)
	}
}

type recordDetail struct{ detail string }

func (r *recordDetail) Record(_ context.Context, action, _, outcome, detail string) error {
	if action == "job.create" && outcome == "ok" {
		r.detail = detail
	}
	return nil
}

func TestAHiveSeesOnlyItsOwnJobs(t *testing.T) {
	s := newService(t)
	create(t, s, runToken("prod", "c1", "run-1", 1), "hived-prod")
	create(t, s, runToken("dev", "c1", "run-1", 1), "hived-dev")

	for _, ctx := range []context.Context{runToken("dev", "c1", "run-1", 1), operatorToken("dev", "")} {
		if _, err := s.Get(ctx, "hived:dev", "hived-prod"); !errors.Is(err, ErrNotFound) {
			t.Errorf("dev reads prod's job: %v", err)
		}
		if _, err := s.Stop(ctx, "hived:dev", "hived-prod"); !errors.Is(err, ErrNotFound) {
			t.Errorf("dev stops prod's job: %v", err)
		}
		if err := s.Delete(ctx, "hived:dev", "hived-prod"); !errors.Is(err, ErrNotFound) {
			t.Errorf("dev deletes prod's job: %v", err)
		}
		if items, _, _ := s.List(ctx, "hived:dev", nil, 0, 0); len(items) != 1 || items[0].Name != "hived-dev" {
			t.Errorf("dev lists %v", jobNames(items))
		}
	}
	// Even an owner argument naming the other hive doesn't help: the scope
	// comes from the token.
	if _, err := s.Get(runToken("dev", "c1", "run-1", 1), "hived:prod", "hived-prod"); !errors.Is(err, ErrNotFound) {
		t.Errorf("dev reads prod's job with prod as owner: %v", err)
	}
	// A user who is not a hive does not see them either.
	if _, err := s.Get(context.Background(), "alice", "hived-prod"); !errors.Is(err, ErrNotFound) {
		t.Errorf("alice reads a hive's job: %v", err)
	}
}

func TestARunTokenSeesOnlyItsRun(t *testing.T) {
	s := newService(t)
	s.cfg.MaxActivePerOwner = 10
	create(t, s, runToken("prod", "c1", "run-1", 1), "r1a1")
	create(t, s, runToken("prod", "c1", "run-1", 2), "r1a2")
	create(t, s, runToken("prod", "c1", "run-2", 1), "r2a1")
	create(t, s, runToken("prod", "c2", "run-3", 1), "r3a1")

	for name, tc := range map[string]struct {
		ctx  context.Context
		want string
	}{
		"run token, any attempt": {runToken("prod", "c1", "run-1", 1), "r1a1,r1a2"},
		"operator of c1":         {operatorToken("prod", "c1"), "r1a1,r1a2,r2a1"},
		"operator of all":        {operatorToken("prod", ""), "r1a1,r1a2,r2a1,r3a1"},
	} {
		items, _, err := s.List(tc.ctx, "hived:prod", nil, 0, 0)
		if err != nil || strings.Join(jobNames(items), ",") != tc.want {
			t.Errorf("%s: lists %v (%v), want %s", name, jobNames(items), err, tc.want)
		}
	}
	ctx := runToken("prod", "c1", "run-1", 1)
	if err := s.Delete(ctx, "hived:prod", "r2a1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("run-1 deletes run-2's job: %v", err)
	}
	if err := s.Delete(ctx, "hived:prod", "r1a2"); err != nil {
		t.Errorf("run-1 deletes its own job: %v", err)
	}
	if err := s.Delete(operatorToken("prod", "c1"), "hived:prod", "r3a1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("an operator of c1 deletes a job of c2: %v", err)
	}
}

func TestOnlyARunTokenCreates(t *testing.T) {
	s := newService(t)
	if _, _, err := s.Create(operatorToken("prod", ""), "hived:prod", drone("x")); !authz.IsDenied(err) {
		t.Fatalf("operator create: %v", err)
	}
}

// The labels that say which Run created a job can't be set by a client.
func TestClientsCantSetHivedLabels(t *testing.T) {
	s := newService(t)
	for _, k := range []string{vibedv1.LabelHivedHive, vibedv1.LabelHivedRun} {
		req := drone("x")
		req.Labels = map[string]string{k: "prod"}
		if _, _, err := s.Create(context.Background(), "alice", req); !errors.Is(err, ErrInvalid) {
			t.Errorf("label %s: %v", k, err)
		}
	}
}

// An Authorizer can deny a hive more, never allow it more.
func TestAnAuthorizerDoesNotWidenAHive(t *testing.T) {
	s := newService(t)
	create(t, s, runToken("prod", "c1", "run-1", 1), "hived-prod")
	s.Authz = allowAll{}
	if _, err := s.Get(runToken("dev", "c1", "run-1", 1), "hived:dev", "hived-prod"); !errors.Is(err, ErrNotFound) {
		t.Errorf("with an allow-all authorizer dev reads prod's job: %v", err)
	}
}

type allowAll struct{}

func (allowAll) Authorize(context.Context, authz.Request) error { return nil }

func jobNames(items []vibedv1.VibedJob) []string {
	out := []string{}
	for _, j := range items {
		out = append(out, j.Name)
	}
	return out
}
