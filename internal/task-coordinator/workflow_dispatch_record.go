package taskcoordinator

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode"
)

// recordOriginalDispatch 供任务派发事务调用，不是内部 HTTP 写入口。
// 调用者须先验权并持有原任务写事务；提交前不得向 Engine 交付授权引用。
// 重复引用不覆盖任何已登记材料，调用者须复用原本已持久化的派发结果。
func recordOriginalDispatch(ctx context.Context, tx *sql.Tx, d originalDispatch) error {
	if tx == nil || !d.valid() {
		return Invalid
	}
	// 复用原受理事务的租户；不覆盖调用方已设置的 RLS 上下文。
	const scope = `SELECT current_setting('control_plane.tenant_id', true) WHERE NOT pg_is_in_recovery()`
	var scoped sql.NullString
	if err := tx.QueryRowContext(ctx, scope).Scan(&scoped); err != nil {
		return PolicyDown
	}
	if !scoped.Valid || scoped.String != d.Tenant {
		return Forbidden
	}
	// 锁住原任务，避免登记时和任务状态更新交错；读取路径仍重新核对当前尝试。
	var task string
	err := tx.QueryRowContext(ctx, lockDispatchTaskSQL, d.Tenant, d.Environment, d.Employee, d.Task).Scan(&task)
	if errors.Is(err, sql.ErrNoRows) {
		return Forbidden
	}
	if err != nil {
		return PolicyDown
	}
	var grant string
	err = tx.QueryRowContext(ctx, recordDispatchSQL, d.Tenant, d.Environment, d.Employee,
		d.Grant, d.Task, d.Attempt, d.Subject, d.Workflow, d.Version, d.Purpose, d.Release,
		d.Definition, d.Manifest, d.ExpiresAt.UTC().Truncate(time.Microsecond),
		d.Input, d.Deadline.UTC().Truncate(time.Microsecond), d.Budget).Scan(&grant)
	if errors.Is(err, sql.ErrNoRows) {
		return Forbidden
	}
	if err != nil {
		return PolicyDown
	}
	return nil
}

// valid 限制派发引用和双摘要的形态；目的为 RELEASE 必须确切绑定一个原发布引用。
func (d originalDispatch) valid() bool {
	return validDispatchParts(d.Tenant, d.Environment, d.Employee) &&
		validDispatchParts(d.Grant, d.Task, d.Attempt, d.Subject, d.Workflow, d.Version) &&
		((d.Purpose == "DEBUG" && d.Release == "") || (d.Purpose == "RELEASE" && validDispatchParts(d.Release))) &&
		digestPattern.MatchString(d.Definition) && digestPattern.MatchString(d.Manifest) && !d.ExpiresAt.IsZero() &&
		validDispatchParts(d.Input) && !d.Deadline.IsZero() && (d.Budget == "" || validDispatchParts(d.Budget))
}

const lockDispatchTaskSQL = `
SELECT id FROM task_runtime.tasks WHERE (tenant,environment,employee,id) = ($1,$2,$3,$4)
AND status IN ('QUEUED','RUNNING','RECOVERING') FOR UPDATE`

// 插入基于主库当前时间和最高尝试序号；重放引用留给原始派发事务的幂等结果处理。
const recordDispatchSQL = `
INSERT INTO task_runtime.workflow_version_dispatches
(tenant, environment, employee, grant_ref, task_id, attempt_id, engine_subject, workflow_id, version_id,
 purpose, release_ref, definition_digest, manifest_digest, expires_at, input_snapshot_ref, deadline_at, budget_ref)
SELECT $1,$2,$3,$4,$5,$6,$7,$8,$9,$10,NULLIF($11,''),$12,$13,$14,$15,$16,NULLIF($17,'')
WHERE $14 > clock_timestamp() AND $16 > clock_timestamp() AND $6 = (
    SELECT id FROM task_runtime.attempts WHERE (tenant,environment,employee,task_id) = ($1,$2,$3,$5)
    ORDER BY ordinal DESC LIMIT 1
) AND EXISTS (
    SELECT 1 FROM task_runtime.operations
    WHERE (tenant,environment,employee,task_id,attempt_id) = ($1,$2,$3,$5,$6)
      AND status IN ('QUEUED','RUNNING')
)
ON CONFLICT DO NOTHING RETURNING grant_ref`

type originalDispatch struct {
	Tenant, Environment, Employee string
	Grant, Task, Attempt, Subject string
	Workflow, Version, Purpose    string
	Release, Definition, Manifest string
	ExpiresAt                     time.Time
	// 启动约束独立于授权有效期；输入引用与预算不能由 Engine 改写。
	Input, Budget string
	Deadline      time.Time
}

// validDispatchParts 保留旧协议的标识校验，拒绝首尾空白与控制字符。
func validDispatchParts(parts ...string) bool {
	for _, p := range parts {
		if p == "" || strings.TrimSpace(p) != p || strings.IndexFunc(p, unicode.IsControl) >= 0 {
			return false
		}
	}
	return true
}
