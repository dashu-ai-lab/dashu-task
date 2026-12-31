package taskcoordinator

import (
	"context"
	"database/sql"
	"time"
)

// debugIDs 统一生成服务端引用；原键重放不会再次进入此阶段。
// 快照使用独立 ID，不能与工作流版本、根任务或操作引用混用。
type debugIDs struct{ config, task, attempt, operation, grant, snapshot string }

func newDebugIDs() (debugIDs, error) {
	var ids debugIDs
	for _, target := range []*string{&ids.config, &ids.task, &ids.attempt, &ids.operation, &ids.grant, &ids.snapshot} {
		v, err := newID()
		if err != nil {
			return debugIDs{}, Internal
		}
		*target = v
	}
	return ids, nil
}

// debugStoredConfig 只存权威确定的不可变运行计划，不伪造成 Harness Config。
// 与既有 configs 表共享引用和作用域，独立版本标识使普通配置确认失败关闭。
type debugStoredConfig struct {
	Kind, Workflow, Version, Definition, Manifest string
	EngineSubject, PolicyRevision, SnapshotRef    string
	RequestDigest                                 string
}

// debugInputSnapshot 保存受限调试输入，材料均为确切引用。任务摘要不含 input_values。
// 快照引用为服务端生成的 ID，摘要同时绑定原请求和专用配置。
type debugInputSnapshot struct {
	Ref     string
	Request DebugRequest
	Config  Ref
}

// acceptDebugTx 消费已经核验的调试计划；任一步失败，外层回滚所有事实。
// 即使审计意图或原派发写入失败，也不允许出现只有根任务的半受理状态。
func acceptDebugTx(ctx context.Context, tx *sql.Tx, p Principal, key string, in DebugRequest, request string,
	plan DebugPlan, now time.Time) (Accepted, error) {
	ids, err := newDebugIDs()
	if err != nil {
		return Accepted{}, err
	}
	profile := debugStoredConfig{
		Kind: "WORKFLOW_DEBUG", Workflow: plan.Workflow, Version: plan.Version,
		Definition: plan.Definition, Manifest: plan.Manifest, EngineSubject: plan.EngineSubject,
		PolicyRevision: plan.PolicyRevision, SnapshotRef: ids.snapshot, RequestDigest: request,
	}
	config := Ref{ID: ids.config, Version: debugConfigVersion, Digest: digest(profile)}
	snapshot := debugInputSnapshot{Ref: ids.snapshot, Request: in, Config: config}
	preview := digest(snapshot)
	if err := writeDebugSnapshot(ctx, tx, p, config, profile, snapshot, preview, plan.ExpiresAt); err != nil {
		return Accepted{}, err
	}
	if err := writeDebugTask(ctx, tx, p, ids, config, preview, key, request, in, now); err != nil {
		return Accepted{}, err
	}
	if err := recordDebugDispatch(ctx, tx, p, ids, plan); err != nil {
		return Accepted{}, err
	}
	if err := commit(tx); err != nil {
		return Accepted{}, err
	}
	return Accepted{Operation: ids.operation, Status: "ACCEPTED", Task: ids.task}, nil
}

// writeDebugSnapshot 复用配置与预览的外键关系。这里的预览是服务端内部锁定快照，
// 不是供 OPEN 创建任务消费的预检回复；其内容和版本均不能通过 OPEN 的确认校验。
func writeDebugSnapshot(ctx context.Context, tx *sql.Tx, p Principal, c Ref, profile debugStoredConfig,
	snapshot debugInputSnapshot, preview string, expires time.Time) error {
	const configSQL = `INSERT INTO task_runtime.configs
		(tenant,environment,employee,id,version_id,digest,device,lane,expires_at,profile)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`
	if _, err := tx.ExecContext(ctx, configSQL, p.Tenant, p.Environment, p.Employee, c.ID,
		c.Version, c.Digest, p.Device, p.Lane, expires, encode(profile)); err != nil {
		return Internal
	}
	const previewSQL = `INSERT INTO task_runtime.previews
		(tenant,environment,employee,digest,device,lane,expires_at,input_digest,
		 config_id,config_version,config_digest,body)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`
	if _, err := tx.ExecContext(ctx, previewSQL, p.Tenant, p.Environment, p.Employee, preview, p.Device,
		p.Lane, expires, profile.RequestDigest, c.ID, c.Version, c.Digest, encode(snapshot)); err != nil {
		return Internal
	}
	return nil
}

// writeDebugTask 沿用任务和操作现有状态枚举；不写 BACKGROUND execution_mode，
// 避免普通 Worker 领取只允许 Workflow Engine 使用的任务。
func writeDebugTask(ctx context.Context, tx *sql.Tx, p Principal, ids debugIDs, c Ref,
	preview, key, request string, in DebugRequest, now time.Time) error {
	projection := struct {
		Kind      string `json:"kind"`
		Materials []Ref  `json:"material_refs"`
	}{"WORKFLOW", in.Materials}
	const taskSQL = `INSERT INTO task_runtime.tasks
		(tenant,environment,employee,id,preview_digest,device,lane,input,status,stage,updated_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,'QUEUED','ACCEPTED',$9)`
	const attemptSQL = `INSERT INTO task_runtime.attempts
		(tenant,environment,employee,id,task_id,config_id,config_version,config_digest,ordinal)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,1)`
	const operationSQL = `INSERT INTO task_runtime.operations
		(tenant,environment,employee,id,task_id,attempt_id,status,updated_at)
		VALUES($1,$2,$3,$4,$5,$6,'QUEUED',$7)`
	const commandSQL = `INSERT INTO task_runtime.commands
		(tenant,environment,employee,command_key,request_digest,operation_id) VALUES($1,$2,$3,$4,$5,$6)`
	const auditSQL = `INSERT INTO task_runtime.audit_outbox
		(tenant,environment,employee,operation_id,action,request_digest,created_at)
		VALUES($1,$2,$3,$4,'task.create',$5,$6)`
	statements := []struct {
		query string
		args  []any
	}{
		{taskSQL, []any{p.Tenant, p.Environment, p.Employee, ids.task, preview,
			p.Device, p.Lane, encode(projection), now}},
		{attemptSQL, []any{p.Tenant, p.Environment, p.Employee, ids.attempt, ids.task, c.ID, c.Version, c.Digest}},
		{operationSQL, []any{p.Tenant, p.Environment, p.Employee, ids.operation, ids.task, ids.attempt, now}},
		{commandSQL, []any{p.Tenant, p.Environment, p.Employee, key, request, ids.operation}},
		{auditSQL, []any{p.Tenant, p.Environment, p.Employee, ids.operation, request, now}},
	}
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement.query, statement.args...); err != nil {
			return Internal
		}
	}
	return nil
}
