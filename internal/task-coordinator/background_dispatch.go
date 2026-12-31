package taskcoordinator

import (
	"context"
	"database/sql"
	"time"
)

// PostgresBackgroundDispatch reads Governance-owned facts from a primary DB.
// Use a dedicated SELECT-only role. It must never share a pool whose only
// connection can be held by the task transaction calling Permit.
// The reader does not attest the Worker identity: its caller supplies a principal
// after Identity validates the bearer and certificate. These facts cannot be
// reused as destination credentials, recovery evidence, or permission to send.
type PostgresBackgroundDispatch struct{ db *sql.DB }

var _ BackgroundDispatchSource = (*PostgresBackgroundDispatch)(nil)

// NewPostgresBackgroundDispatch has no local default or migration side effects.
// Apply the candidate migration and SELECT grants separately before wiring it.
// The constructor deliberately does not ping or use owner credentials: missing
// relations or privileges surface as PolicyDown on a real read, never as an empty
// queue or an implicit allow. Default startup does not wire this reader.
func NewPostgresBackgroundDispatch(db *sql.DB) (*PostgresBackgroundDispatch, error) {
	if db == nil {
		return nil, Invalid
	}
	return &PostgresBackgroundDispatch{db: db}, nil
}

// read 保留布尔事实的原语义：缺失容量观测等无行结果不是可靠的否定结论。
func (s *PostgresBackgroundDispatch) read(
	ctx context.Context, tenant, query string, args ...any,
) (bool, error) {
	var allowed bool
	if err := s.readRow(ctx, tenant, query, args, &allowed); err != nil {
		return false, PolicyDown
	}
	return allowed, nil
}

// readRow 从主库读一次当前事实，限制持有任务行锁期间的外部读取时间。
// Read Committed 在实际决策语句取得快照，不沿用更早的租户初始化快照。
// 此事务与任务写事务独立，只提供时点事实，不提供下游执行或撤权的原子顺序。
func (s *PostgresBackgroundDispatch) readRow(
	ctx context.Context, tenant, query string, args []any, dest ...any,
) error {
	if s == nil || s.db == nil {
		return PolicyDown
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted, ReadOnly: true})
	if err != nil {
		return PolicyDown
	}
	defer tx.Rollback()
	// 拒绝备库，避免旧的肯定结果掩盖已经提交的撤权。
	// 事务级租户设置不会泄露到连接池的后续请求；查询仍必须带显式租户谓词。
	const setup = `SELECT set_config('control_plane.tenant_id',$1,true) WHERE NOT pg_is_in_recovery()`
	var scoped string
	if err := tx.QueryRowContext(ctx, setup, tenant).Scan(&scoped); err != nil || scoped != tenant {
		return PolicyDown
	}
	// 保留无行结果，让目标授权区分已知无授权和权威库不可用。
	if err := tx.QueryRowContext(ctx, query, args...).Scan(dest...); err != nil {
		if err == sql.ErrNoRows && ctx.Err() == nil {
			return err
		}
		return PolicyDown
	}
	// 只有完整读取并成功结束事务，才可以向上层返回肯定事实。
	if tx.Commit() != nil || ctx.Err() != nil {
		return PolicyDown
	}
	return nil
}

// Use database time for all validity windows. A recorded revocation is sticky
// until the facts publisher explicitly replaces it; clock skew cannot undo it.
const currentWorkerAction = `
 SELECT 1 FROM task_runtime.background_worker_actions a
 WHERE a.tenant=$1 AND a.environment=$2 AND a.lane=$3 AND a.worker=$4 AND a.action=$5
   AND a.revoked_at IS NULL AND a.valid_from<=statement_timestamp() AND a.valid_until>statement_timestamp()`

// AuthorizeWorker distinguishes a missing/revoked grant from an unavailable authority.
// Claim, read and renew are distinct grants. A permitted action does not extend
// to a specific task until CheckDispatch also succeeds for the same action.
func (s *PostgresBackgroundDispatch) AuthorizeWorker(ctx context.Context, w WorkerPrincipal, action string) error {
	if !w.valid() {
		return Unauthorized
	}
	if !backgroundPolicyAction(action) {
		return Forbidden
	}
	allowed, err := s.read(ctx, w.Tenant, `SELECT EXISTS (`+currentWorkerAction+`)`,
		w.Tenant, w.Environment, w.Lane, w.Worker, action)
	if err != nil {
		return err
	}
	if !allowed {
		return Forbidden
	}
	return nil
}

// Capacity is an observation only; even a positive value reserves nothing.
// A future timestamp is as unusable as an expired one. Only a fresh row with
// zero available slots is authoritative evidence of no capacity.
// This check does not use lease expiry as evidence that a slot is safe to reuse.
func (s *PostgresBackgroundDispatch) Capacity(ctx context.Context, w WorkerPrincipal) (bool, error) {
	if !w.valid() {
		return false, Unauthorized
	}
	const query = `SELECT available_slots>0 FROM task_runtime.background_worker_capacity
 WHERE tenant=$1 AND environment=$2 AND lane=$3 AND worker=$4
   AND observed_at<=statement_timestamp() AND valid_until>statement_timestamp()`
	return s.read(ctx, w.Tenant, query, w.Tenant, w.Environment, w.Lane, w.Worker)
}

// CheckDispatch uses the locked caller's task projection. The action and exact
// grant are checked in one statement, without re-reading or locking the task.
// The database key includes both attempt and immutable configuration so a grant
// from a previous retry or configuration revision cannot follow a logical task.
// The policy still checks current employee eligibility, material access and the
// release fence after a positive dispatch decision. The persisted empty project
// is a distinct value for projectless tasks, not a wildcard for projects.
func (s *PostgresBackgroundDispatch) CheckDispatch(
	ctx context.Context, w WorkerPrincipal, task WorkerTaskScope, action string,
) (bool, error) {
	if !w.valid() {
		return false, Unauthorized
	}
	if !backgroundPolicyAction(action) {
		return false, Forbidden
	}
	if !singleModelBackground(w, task) {
		return false, nil
	}
	const query = `SELECT EXISTS (` + currentWorkerAction + `
   AND EXISTS (SELECT 1 FROM task_runtime.background_task_grants g
    WHERE (g.tenant,g.environment,g.lane,g.worker,g.action)=(a.tenant,a.environment,a.lane,a.worker,a.action)
      AND g.employee=$6 AND g.project=$7 AND g.task_id=$8 AND g.attempt_id=$9
      AND g.config_id=$10 AND g.config_version=$11 AND g.config_digest=$12
      AND g.revoked_at IS NULL AND g.valid_from<=statement_timestamp() AND g.valid_until>statement_timestamp()))`
	ref := task.Config.Ref
	return s.read(ctx, w.Tenant, query, w.Tenant, w.Environment, w.Lane, w.Worker, action,
		task.Owner.Employee, task.Input.Project, task.TaskID, task.AttemptID, ref.ID, ref.Version, ref.Digest)
}
