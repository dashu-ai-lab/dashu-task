package taskcoordinator

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestPostgresResultsUpgrade(t *testing.T) {
	ctx, owner, db, _ := fixture(t, true)
	a := &testAuthority{}
	l := &testLeaseAuthority{}
	s, _ := NewWithClaims(db, a, time.Minute, l, time.Minute)
	in := testInput()
	p, e := s.Preview(ctx, principal, in)
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.Start(ctx, principal, "upgrade-create-0001", Submit{in, p.Digest})
	if e != nil {
		t.Fatal(e)
	}
	task, e := s.GetTask(ctx, principal, r.Task)
	if e != nil {
		t.Fatal(e)
	}
	claim, e := s.ClaimLocal(ctx, principal, "upgrade-claim-0001", task.ID, task.Attempt)
	if e != nil {
		t.Fatal(e)
	}
	var role string
	if e = db.QueryRowContext(ctx, `SELECT current_user`).Scan(&role); e != nil {
		t.Fatal(e)
	}
	migration, e := os.ReadFile("../../schema/003_task_results.sql")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = owner.ExecContext(ctx, string(migration)); e != nil {
		t.Fatal(e)
	}
	grant, e := os.ReadFile("../../schema/grant_task_results.sql")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = owner.ExecContext(ctx, strings.ReplaceAll(string(grant), `:"runtime_role"`, pgx.Identifier{role}.Sanitize())); e != nil {
		t.Fatal(e)
	}
	upgraded, e := NewWithResults(db, a, time.Minute, l, time.Minute, &testResults{})
	if e != nil {
		t.Fatal(e)
	}
	v, e := upgraded.GetTask(ctx, principal, task.ID)
	if e != nil || v.Config != task.Config || v.Attempt != task.Attempt || len(v.Artifacts) != 0 || v.Artifacts == nil || v.Sequence != 0 {
		t.Fatal(v, e)
	}
	c, e := upgraded.GetLocalClaim(ctx, principal, task.ID, claim.ID)
	if e != nil || c.Epoch != claim.Epoch || c.Delegation != claim.Delegation {
		t.Fatal(c, e)
	}
	v, e = upgraded.RecordEvent(ctx, principal, "upgrade-event-0001", task.ID, c.ID, ClaimEvent{"start", c.Epoch, 1, "STARTED", "upgrade"})
	if e != nil || v.Status != "RUNNING" || v.Sequence != 1 {
		t.Fatal(v, e)
	}
	v, e = upgraded.Complete(ctx, principal, "upgrade-result-0001", task.ID, c.ID, Result{Epoch: c.Epoch, Outcome: "SUCCEEDED", Artifacts: []Ref{}})
	if e != nil || v.Status != "SUCCEEDED" || v.Sequence != 2 {
		t.Fatal(v, e)
	}
}
