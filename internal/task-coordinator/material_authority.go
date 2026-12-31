package taskcoordinator

import (
	"context"
	"database/sql"
	"encoding/json"
)

// PostgresTaskMaterials 读取源系统发布的精确材料授权事实。
// 不读取材料正文、不制造授权；依赖异常时不得回退到默认许可。
type PostgresTaskMaterials struct{ db *sql.DB }

func NewPostgresTaskMaterials(ctx context.Context, db *sql.DB) (*PostgresTaskMaterials, error) {
	if db == nil {
		return nil, Invalid
	}
	var ready bool
	// The read role must not own the schema, facts or withdrawal guard. ACLs
	// alone cannot prevent an owner from changing the material authority. The
	// pg_trigger masks are BEFORE ROW UPDATE|DELETE (27) and BEFORE TRUNCATE (34).
	const query = `SELECT current_user=session_user AND NOT r.rolsuper AND NOT r.rolbypassrls
	 AND NOT r.rolcreaterole AND NOT r.rolcreatedb AND NOT pg_is_in_recovery()
	 AND c.relrowsecurity AND c.relforcerowsecurity AND c.relpersistence='p'
	 AND NOT pg_has_role(current_user,c.relowner,'MEMBER')
	 AND has_schema_privilege(n.oid,'USAGE') AND NOT has_schema_privilege(n.oid,'CREATE')
	 AND NOT pg_has_role(current_user,n.nspowner,'MEMBER')
	 AND has_table_privilege(current_user,c.oid,'SELECT')
	 AND NOT has_any_column_privilege(current_user,c.oid,'INSERT, UPDATE')
	 AND NOT has_table_privilege(current_user,c.oid,'DELETE, TRUNCATE, TRIGGER')
	 AND NOT pg_has_role(current_user,p.proowner,'MEMBER')
	 AND (SELECT count(*)=2 FROM pg_trigger t WHERE t.tgrelid=c.oid AND t.tgfoid=p.oid
	      AND t.tgenabled IN ('O','A') AND NOT t.tgisinternal
	      AND ((t.tgname='material_access_withdraw' AND t.tgtype=27)
	        OR (t.tgname='material_access_no_truncate' AND t.tgtype=34)))
	 FROM pg_roles r JOIN pg_class c ON c.oid=to_regclass('task_material.access_facts')
	 JOIN pg_namespace n ON n.oid=c.relnamespace
	 JOIN pg_proc p ON p.oid=to_regprocedure('task_material.guard_access_fact()')
	 WHERE r.rolname=current_user`
	if err := db.QueryRowContext(ctx, query).Scan(&ready); err != nil || !ready {
		return nil, PolicyDown
	}
	return &PostgresTaskMaterials{db}, nil
}

// CheckMaterials 只在同一事务快照内核对精确版本、摘要与当前未撤回授权。
// 缺少真实连接或调用已取消时，不能返回看似完整的授权结果。
func (s *PostgresTaskMaterials) CheckMaterials(
	ctx context.Context, p Principal, project string, refs []Ref,
) ([]MaterialDecision, error) {
	if !p.valid() || (project != "" && !id(project)) || len(refs) > 100 {
		return nil, Invalid
	}
	if s == nil || s.db == nil || ctx.Err() != nil {
		return nil, PolicyDown
	}
	seen := make(map[Ref]bool, len(refs))
	for _, ref := range refs {
		if !ref.valid() || seen[ref] {
			return nil, Invalid
		}
		seen[ref] = true
	}
	out := make([]MaterialDecision, 0, len(refs))
	if len(refs) == 0 {
		return out, nil
	}
	input, err := json.Marshal(refs)
	if err != nil {
		return nil, PolicyDown
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, PolicyDown
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT set_config('control_plane.tenant_id',$1,true)`, p.Tenant); err != nil {
		return nil, PolicyDown
	}
	// Evaluate the whole batch under one statement snapshot and one as-of time.
	const check = `SELECT r.id,r.version_id,r.digest,EXISTS (
	 SELECT 1 FROM task_material.access_facts a WHERE a.tenant=$1 AND a.environment=$2
	 AND a.employee=$3 AND a.lane=$4 AND a.project_ref=$5 AND a.material_id=r.id
	 AND a.version_id=r.version_id AND a.digest=r.digest AND a.withdrawn_at IS NULL
	 AND a.effective_at<=statement_timestamp() AND statement_timestamp()<a.expires_at)
	 FROM jsonb_to_recordset($6::jsonb) AS r(id text,version_id text,digest text)`
	rows, err := tx.QueryContext(ctx, check, p.Tenant, p.Environment, p.Employee, p.Lane, project, string(input))
	if err != nil {
		return nil, PolicyDown
	}
	defer rows.Close()
	for rows.Next() {
		var v MaterialDecision
		if err := rows.Scan(&v.Ref.ID, &v.Ref.Version, &v.Ref.Digest, &v.Visible); err != nil || !seen[v.Ref] {
			return nil, PolicyDown
		}
		delete(seen, v.Ref)
		out = append(out, v)
	}
	if rows.Err() != nil || len(seen) != 0 || tx.Commit() != nil {
		return nil, PolicyDown
	}
	return out, nil
}
