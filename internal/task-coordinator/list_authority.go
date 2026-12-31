package taskcoordinator

import (
	"context"
	"database/sql"
	"net/http"
)

// TaskListReader exposes only the current employee's list. The authority pool
// is separate so per-row decisions never wait on the listing transaction's pool.
func NewTaskListReader(store, grants *sql.DB) (*Service, error) {
	if store == nil || grants == nil || store == grants {
		return nil, Invalid
	}
	return &Service{db: store, authority: taskReadAuthority{grants}}, nil
}

// CheckTaskListReady verifies the installed schema and the effective privileges
// of both pools before the pilot opens a listener. It does not read any tenant data.
func (s *Service) CheckTaskListReady(ctx context.Context) error {
	if s == nil {
		return Invalid
	}
	a, ok := s.authority.(taskReadAuthority)
	if !ok || s.db == nil || a.db == nil {
		return Invalid
	}
	const privileges = `SELECT coalesce(bool_and(coalesce(has_table_privilege(to_regclass(r.table_name), r.privilege), false)), false)
		AND has_schema_privilege(to_regnamespace('task_runtime'), 'USAGE')
		FROM unnest($1::text[], $2::text[]) AS r(table_name, privilege)`
	check := func(db *sql.DB, names, ops []string) error {
		var ready bool
		if err := db.QueryRowContext(ctx, privileges, names, ops).Scan(&ready); err != nil || !ready {
			return PolicyDown
		}
		return nil
	}
	if err := check(s.db, []string{"task_runtime.tasks", "task_runtime.attempts", "task_runtime.operations",
		"task_runtime.task_list_cursors", "task_runtime.task_list_cursors"},
		[]string{"SELECT", "SELECT", "SELECT", "SELECT", "INSERT"}); err != nil {
		return err
	}
	return check(a.db, []string{"task_runtime.task_read_grants"}, []string{"SELECT"})
}

func (s *Service) MountTaskList(m *http.ServeMux, auth Authenticator) error {
	if s == nil || m == nil || auth == nil {
		return Invalid
	}
	if _, ok := s.authority.(taskReadAuthority); !ok {
		return Invalid
	}
	m.HandleFunc("GET /internal/v1/tasks", endpoint(auth, taskBFFAudience, s.listTasksHTTP))
	return nil
}

type taskReadAuthority struct{ db *sql.DB }

func (a taskReadAuthority) Authorize(ctx context.Context, p Principal, action, object string) error {
	if !p.valid() || (action != "task.list" && action != "task.read") ||
		(object == "" && action != "task.list") || (object != "" && !id(object)) {
		return Forbidden
	}
	tx, err := a.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return PolicyDown
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT set_config('control_plane.tenant_id',$1,true)`, p.Tenant); err != nil {
		return PolicyDown
	}
	var allowed bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM task_runtime.task_read_grants
		WHERE tenant=$1 AND environment=$2 AND employee=$3 AND lane=$4 AND action=$5 AND object_ref=$6
		AND revoked_at IS NULL AND valid_from<=statement_timestamp() AND statement_timestamp()<expires_at)`,
		p.Tenant, p.Environment, p.Employee, p.Lane, action, object).Scan(&allowed)
	if err != nil || tx.Commit() != nil {
		return PolicyDown
	}
	if !allowed {
		return Forbidden
	}
	return nil
}

func (taskReadAuthority) Resolve(context.Context, Principal, ResolutionInput) (ConfigFacts, error) {
	return ConfigFacts{}, Forbidden
}
func (taskReadAuthority) Confirm(context.Context, Principal, Config) error { return Forbidden }
func (taskReadAuthority) Assess(context.Context, Principal, Input, ResolveForAssessment) (Assessment, error) {
	return Assessment{}, Forbidden
}
