package taskcoordinator

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

func setupBackgroundDispatch(t *testing.T) (context.Context, *sql.DB, *PostgresBackgroundDispatch) {
	t.Helper()
	ctx, owner, reader, _ := fixture(t, false)
	var role string
	if err := reader.QueryRowContext(ctx, `SELECT current_user`).Scan(&role); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"006_background_dispatch.sql", "grant_background_dispatch.sql"} {
		script, err := os.ReadFile("../../schema/" + file)
		if err != nil {
			t.Fatal(err)
		}
		q := strings.ReplaceAll(string(script), `:"dispatch_read_role"`, pgx.Identifier{role}.Sanitize())
		if _, err := owner.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := reader.ExecContext(ctx, `DELETE FROM task_runtime.background_worker_actions`); err == nil {
		t.Fatal("dispatch reader has write privileges")
	}
	source, err := NewPostgresBackgroundDispatch(reader)
	if err != nil {
		t.Fatal(err)
	}
	return ctx, owner, source
}

func dispatchFixtureExec(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(ctx, query, args...); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresBackgroundDispatchGrants(t *testing.T) {
	ctx, owner, source := setupBackgroundDispatch(t)
	w, task := backgroundPolicyTask()
	const action = "worker.claim"
	if err := source.AuthorizeWorker(ctx, w, action); !errors.Is(err, Forbidden) {
		t.Fatalf("missing action grant: %v", err)
	}
	const seedAction = `INSERT INTO task_runtime.background_worker_actions
 VALUES($1,$2,$3,$4,$5,now()-interval '1 minute',now()+interval '5 minutes',NULL)`
	dispatchFixtureExec(t, ctx, owner, seedAction, w.Tenant, w.Environment, w.Lane, w.Worker, action)
	if err := source.AuthorizeWorker(ctx, w, action); err != nil {
		t.Fatal(err)
	}
	if ok, err := source.CheckDispatch(ctx, w, task, action); ok || err != nil {
		t.Fatalf("an action grant is not a task grant: %v %v", ok, err)
	}
	const seedGrant = `INSERT INTO task_runtime.background_task_grants VALUES
 ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,now()-interval '1 minute',now()+interval '5 minutes',NULL)`
	ref := task.Config.Ref
	dispatchFixtureExec(t, ctx, owner, seedGrant, w.Tenant, w.Environment, w.Lane, w.Worker, action,
		task.Owner.Employee, task.Input.Project, task.TaskID, task.AttemptID, ref.ID, ref.Version, ref.Digest)
	checkExactDispatchScope(t, ctx, source)
	t.Run("tenant RLS independently hides grants", func(t *testing.T) {
		const query = `SELECT EXISTS (SELECT 1 FROM task_runtime.background_task_grants)`
		for _, tenant := range []string{w.Tenant, w.Tenant + "X"} {
			if ok, err := source.read(ctx, tenant, query); ok != (tenant == w.Tenant) || err != nil {
				t.Fatalf("RLS visible=%v error=%v scope=%s", ok, err, tenant)
			}
		}
	})
	for _, table := range []string{"background_task_grants", "background_worker_actions"} {
		t.Run(table+" revoked", func(t *testing.T) {
			q := "UPDATE task_runtime." + table + " SET revoked_at=now()"
			dispatchFixtureExec(t, ctx, owner, q)
			if ok, err := source.CheckDispatch(ctx, w, task, action); ok || err != nil {
				t.Fatalf("revoked dispatch: %v %v", ok, err)
			}
			if table == "background_worker_actions" {
				if err := source.AuthorizeWorker(ctx, w, action); !errors.Is(err, Forbidden) {
					t.Fatalf("revoked action: %v", err)
				}
			}
			dispatchFixtureExec(t, ctx, owner, "UPDATE task_runtime."+table+" SET revoked_at=NULL")
		})
	}
	dispatchFixtureExec(t, ctx, owner, `DROP TABLE task_runtime.background_task_grants`)
	if ok, err := source.CheckDispatch(ctx, w, task, action); ok || !errors.Is(err, PolicyDown) {
		t.Fatalf("authority outage is not a denial: %v %v", ok, err)
	}
}

func checkExactDispatchScope(t *testing.T, ctx context.Context, source *PostgresBackgroundDispatch) {
	t.Helper()
	for _, tc := range []struct {
		name, action string
		mutate       func(*WorkerPrincipal, *WorkerTaskScope)
	}{
		{name: "exact match"},
		{name: "another action", action: "worker.claim.renew"},
		{name: "another worker", mutate: func(w *WorkerPrincipal, _ *WorkerTaskScope) { w.Worker += "X" }},
		{name: "another task", mutate: func(_ *WorkerPrincipal, s *WorkerTaskScope) { s.TaskID += "X" }},
		{name: "another attempt", mutate: func(_ *WorkerPrincipal, s *WorkerTaskScope) { s.AttemptID += "X" }},
		{name: "another employee", mutate: func(_ *WorkerPrincipal, s *WorkerTaskScope) {
			s.Owner.Employee += "X"
		}},
		{name: "another version", mutate: func(_ *WorkerPrincipal, s *WorkerTaskScope) {
			s.Config.Ref.Version += "X"
		}},
		{name: "another digest", mutate: func(_ *WorkerPrincipal, s *WorkerTaskScope) {
			s.Config.Ref.Digest = "sha256:" + strings.Repeat("b", 64)
		}},
		{name: "another project", mutate: func(_ *WorkerPrincipal, s *WorkerTaskScope) {
			s.Input.Project += "X"
			s.Config.Project = project(s.Input.Project)
		}},
		{name: "another tenant", mutate: func(w *WorkerPrincipal, s *WorkerTaskScope) {
			w.Tenant += "X"
			s.Owner.Tenant = w.Tenant
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, task := backgroundPolicyTask()
			if tc.mutate != nil {
				tc.mutate(&w, &task)
			}
			action := tc.action
			if action == "" {
				action = "worker.claim"
			}
			ok, err := source.CheckDispatch(ctx, w, task, action)
			if ok != (tc.name == "exact match") || err != nil {
				t.Fatalf("allow=%v error=%v", ok, err)
			}
		})
	}
}

func TestPostgresBackgroundDispatchCapacity(t *testing.T) {
	ctx, owner, source := setupBackgroundDispatch(t)
	w, _ := backgroundPolicyTask()
	for _, tc := range []struct {
		name, observed, until string
		slots                 int
		ok                    bool
		err                   error
	}{
		{name: "unknown", err: PolicyDown},
		{name: "zero slots", observed: "-1 second", until: "20 seconds"},
		{name: "one slot", observed: "-1 second", until: "20 seconds", slots: 1, ok: true},
		{name: "stale", observed: "-2 seconds", until: "-1 second", slots: 1, err: PolicyDown},
		{name: "future", observed: "1 minute", until: "61 seconds", slots: 1, err: PolicyDown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.observed != "" {
				const q = `INSERT INTO task_runtime.background_worker_capacity
 VALUES($1,$2,$3,$4,$5,now()+$6::text::interval,now()+$7::text::interval)
 ON CONFLICT(tenant,environment,lane,worker) DO UPDATE SET
 available_slots=excluded.available_slots, observed_at=excluded.observed_at,valid_until=excluded.valid_until`
				dispatchFixtureExec(t, ctx, owner, q,
					w.Tenant, w.Environment, w.Lane, w.Worker, tc.slots, tc.observed, tc.until)
			}
			if ok, err := source.Capacity(ctx, w); ok != tc.ok || !errors.Is(err, tc.err) {
				t.Fatalf("capacity=%v error=%v; want %v %v", ok, err, tc.ok, tc.err)
			}
		})
	}
}
