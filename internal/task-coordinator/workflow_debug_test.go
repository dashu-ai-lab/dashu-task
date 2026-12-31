package taskcoordinator

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

type debugAdmissionFixture struct {
	calls   atomic.Int32
	deny    bool
	edit    func(*DebugPlan)
	prepare func(context.Context) error
}

func (a *debugAdmissionFixture) AuthorizeDebug(context.Context, Principal, Credentials, DebugRequest) error {
	if a.deny {
		return Forbidden
	}
	return nil
}

func (a *debugAdmissionFixture) PrepareDebug(ctx context.Context, p Principal, _ Credentials,
	in DebugRequest, d string) (DebugPlan, error) {
	a.calls.Add(1)
	if a.prepare != nil {
		if err := a.prepare(ctx); err != nil {
			return DebugPlan{}, err
		}
	}
	plan := DebugPlan{Actor: p, RequestDigest: d, Workflow: in.Workflow, Version: in.Version, Purpose: "DEBUG",
		Definition: ref("definition").Digest, Manifest: ref("manifest").Digest,
		EngineSubject: "engine", PolicyRevision: "policy", ExpiresAt: time.Now().Add(time.Minute)}
	if a.edit != nil {
		a.edit(&plan)
	}
	return plan, nil
}

var debugCredentials = Credentials{Bearer: "test-only", Delegation: "test-delegation", Audience: taskBFFAudience}

func debugFixtureRequest() DebugRequest {
	return DebugRequest{Workflow: "10000000-0000-4000-8000-000000000001",
		Version:   "10000000-0000-4000-8000-000000000002",
		Inputs:    map[string]any{"count": json.Number("9007199254740993")},
		Materials: []Ref{ref("material")}}
}

func setupDebugStore(t *testing.T) (context.Context, *sql.DB, *Service, *Service, string) {
	t.Helper()
	ctx, owner, db, other := fixture(t, true)
	var role string
	if err := db.QueryRowContext(ctx, `SELECT current_user`).Scan(&role); err != nil {
		t.Fatal(err)
	}
	quoted := pgx.Identifier{role}.Sanitize()
	migrations := []string{"014_workflow_version_dispatch.sql", "015_workflow_dispatch_bounds.sql",
		"grant_workflow_version_dispatch_writer.sql"}
	for _, name := range migrations {
		raw, err := os.ReadFile("../../schema/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := owner.ExecContext(ctx, strings.ReplaceAll(string(raw), `:"dispatch_writer"`, quoted)); err != nil {
			t.Fatal(err)
		}
	}
	a := &testAuthority{}
	s1, err := New(db, a, 2*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := New(other, a, 2*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return ctx, owner, s1, s2, quoted
}

func TestPostgresDebugAcceptance(t *testing.T) {
	ctx, owner, first, second, _ := setupDebugStore(t)
	in := debugFixtureRequest()
	key := "debug-acceptance-001"
	receipt := checkConcurrentDebug(t, ctx, first, second, key, in)
	assertDebugRows(t, owner, 1)
	checkDebugProjection(t, ctx, owner, first, receipt, in)
	checkDebugReplayPolicy(t, ctx, first, key, receipt)
	for _, tc := range []struct {
		name string
		edit func(*DebugRequest, *debugAdmissionFixture)
		want error
	}{
		{"同键异参", func(r *DebugRequest, _ *debugAdmissionFixture) { r.Inputs["count"] = 2 }, KeyConflict},
		{"重放时撤权", func(_ *DebugRequest, a *debugAdmissionFixture) { a.deny = true }, Forbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, a := debugFixtureRequest(), &debugAdmissionFixture{}
			tc.edit(&r, a)
			_, err := first.AcceptWorkflowDebug(ctx, principal, key, r, debugCredentials, a)
			expectErr(t, err, tc.want)
			if a.calls.Load() != 0 {
				t.Fatal("重放或拒绝不得重新准备计划")
			}
			assertDebugRows(t, owner, 1)
		})
	}
}

// 首个请求停在在线权威调用时，第二个同键请求必须能提交；失败的首个调用随后只能返回原回执。
func checkConcurrentDebug(t *testing.T, ctx context.Context, first, second *Service, key string,
	in DebugRequest) Accepted {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	entered, release := make(chan struct{}), make(chan struct{})
	admission := &debugAdmissionFixture{prepare: func(ctx context.Context) error {
		close(entered)
		select {
		case <-release:
			return PolicyDown
		case <-ctx.Done():
			return ctx.Err()
		}
	}}
	type outcome struct {
		receipt Accepted
		err     error
	}
	result := make(chan outcome, 1)
	go func() {
		r, err := first.AcceptWorkflowDebug(ctx, principal, key, in, debugCredentials, admission)
		result <- outcome{r, err}
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("首个请求未进入计划准备")
	}
	winner, err := second.AcceptWorkflowDebug(ctx, principal, key, in, debugCredentials, &debugAdmissionFixture{})
	close(release)
	prior := <-result
	if err != nil || prior.err != nil || prior.receipt != winner || admission.calls.Load() != 1 {
		t.Fatalf("winner=%+v, err=%v; prior=%+v", winner, err, prior)
	}
	return winner
}

type debugReplayAuthority struct {
	*testAuthority
	db   *sql.DB
	deny string
}

func (a debugReplayAuthority) Authorize(_ context.Context, _ Principal, action, _ string) error {
	if a.db.Stats().InUse != 0 {
		return PolicyDown
	}
	if action == a.deny {
		return Forbidden
	}
	return nil
}

// 即使请求参数有冲突，也先校验任务和操作的当前可见性，且不占用数据库连接。
func checkDebugReplayPolicy(t *testing.T, ctx context.Context, base *Service, key string, receipt Accepted) {
	t.Helper()
	for _, tc := range []struct {
		name, deny string
		conflict   bool
		want       error
	}{
		{name: "可见回执", want: nil},
		{name: "任务撤权不暴露冲突", deny: "task.read", conflict: true, want: Forbidden},
		{name: "操作撤权不暴露冲突", deny: "task.operation.read", conflict: true, want: Forbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := debugReplayAuthority{testAuthority: &testAuthority{}, db: base.db, deny: tc.deny}
			svc, err := New(base.db, a, base.ttl)
			if err != nil {
				t.Fatal(err)
			}
			r := debugFixtureRequest()
			if tc.conflict {
				r.Inputs["count"] = 2
			}
			admission := &debugAdmissionFixture{}
			got, err := svc.AcceptWorkflowDebug(ctx, principal, key, r, debugCredentials, admission)
			expectErr(t, err, tc.want)
			if tc.want != nil {
				if got != (Accepted{}) {
					t.Fatal("拒绝时不得返回回执")
				}
			} else if got != receipt {
				t.Fatal("已授权时应返回原回执")
			}
			if admission.calls.Load() != 0 {
				t.Fatal("已有回执时不得重新准备计划")
			}
		})
	}
}

func checkDebugProjection(t *testing.T, ctx context.Context, db *sql.DB, svc *Service, r Accepted, in DebugRequest) {
	t.Helper()
	task, err := svc.GetTask(ctx, principal, r.Task)
	if err != nil || task.Kind != "WORKFLOW" || task.Profile != "TEMPLATE_NODES" || task.Mode != "" {
		t.Fatalf("unexpected task: %+v, %v", task, err)
	}
	var purpose, version, snapshotValue string
	const q = `SELECT d.purpose,d.version_id,p.body->'Request'->'input_values'->>'count'
		FROM task_runtime.workflow_version_dispatches d JOIN task_runtime.tasks t
		ON (d.tenant,d.environment,d.employee,d.task_id)=(t.tenant,t.environment,t.employee,t.id)
		JOIN task_runtime.previews p ON (p.tenant,p.environment,p.employee,p.digest)=
		(t.tenant,t.environment,t.employee,t.preview_digest) WHERE d.task_id=$1 AND d.attempt_id=$2`
	if err := db.QueryRow(q, task.ID, task.Attempt).Scan(&purpose, &version, &snapshotValue); err != nil ||
		purpose != "DEBUG" || version != in.Version || snapshotValue != "9007199254740993" {
		t.Fatalf("debug snapshot binding mismatch: %v", err)
	}
	// 工作流的专用配置不能被普通 Harness 配置入口确认。
	if _, err := svc.ConfirmConfig(ctx, principal, task.Config); err == nil {
		t.Fatal("普通配置确认意外接受工作流快照")
	}
}

func TestPostgresDebugAcceptanceRollback(t *testing.T) {
	ctx, owner, svc, _, role := setupDebugStore(t)
	for _, tc := range []struct {
		name string
		edit func(*DebugPlan)
		want error
	}{
		{"错员工", func(p *DebugPlan) { p.Actor.Employee = "other" }, PolicyDown},
		{"错版本", func(p *DebugPlan) { p.Version = "other" }, PolicyDown},
		{"错用途", func(p *DebugPlan) { p.Purpose = "RELEASE" }, PolicyDown},
		{"过期", func(p *DebugPlan) { p.ExpiresAt = time.Now().Add(-time.Minute) }, PolicyDown},
		{"未绑定原请求", func(p *DebugPlan) { p.RequestDigest = "other" }, PolicyDown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.AcceptWorkflowDebug(ctx, principal, "debug-rollback-001", debugFixtureRequest(),
				debugCredentials, &debugAdmissionFixture{edit: tc.edit})
			expectErr(t, err, tc.want)
			assertDebugRows(t, owner, 0)
		})
	}
	t.Run("派发登记失败整个事务回滚", func(t *testing.T) {
		const revoke = `REVOKE INSERT (grant_ref) ON task_runtime.workflow_version_dispatches FROM `
		if _, err := owner.Exec(revoke + role); err != nil {
			t.Fatal(err)
		}
		_, err := svc.AcceptWorkflowDebug(ctx, principal, "debug-rollback-001", debugFixtureRequest(), debugCredentials,
			&debugAdmissionFixture{})
		expectErr(t, err, Internal)
		assertDebugRows(t, owner, 0)
	})
}

func assertDebugRows(t *testing.T, db *sql.DB, want int) {
	t.Helper()
	for _, table := range []string{"configs", "previews", "tasks", "attempts", "operations", "commands",
		"audit_outbox", "workflow_version_dispatches"} {
		var got int
		if err := db.QueryRow(`SELECT count(*) FROM task_runtime.` + table).Scan(&got); err != nil || got != want {
			t.Fatalf("table=%s, got=%d, want=%d, error=%v", table, got, want, err)
		}
	}
}
