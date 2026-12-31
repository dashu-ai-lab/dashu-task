package taskcoordinator

import (
	"context"
	"database/sql"
)

// 复用现有后台事实读取器，避免引入第二套目标验权协议或默认允许实现。
// 部署需独立应用 010 迁移及目标表 SELECT 授权；旧库缺表时返回 PolicyDown。
var _ RuntimeAuthorizationSource = (*PostgresBackgroundDispatch)(nil)

// exactModelTarget 只接受由任务行锁内的配置解析得出的唯一模型，禁止 MCP 及额外工具。
// 这里核对 Identity 证明的主体和持久归属，不能代替 WorkerService 对 claim、epoch 的当前性检查。
// Proof、Credential 和 Delegation 的真实性由 Identity 负责，读取器不接收原始访问令牌。
func exactModelTarget(w WorkerPrincipal, task WorkerTaskScope, in RuntimeAuthorizationInput, sel []Selection) bool {
	// 先校验可信主体和配置闭包，再访问治理库，避免错误范围的请求探测授权存在性。
	if !w.valid() || !in.valid() || !singleModelBackground(w, task) || in.Kind != "MODEL_GATEWAY" {
		return false
	}
	// 使用持久任务归属而非请求员工字段构造后续查询；两套主体必须完全一致。
	if w != (WorkerPrincipal{in.Tenant, in.Environment, in.Lane, in.Worker}) ||
		in.Employee != task.Owner.Employee || in.Task != task.TaskID || in.Attempt != task.AttemptID ||
		in.Config != task.Config.Ref {
		return false
	}
	// 无项目是独立范围，既不能覆盖某个项目，也不能作为通配项。
	if (in.Project == nil && task.Input.Project != "") ||
		(in.Project != nil && *in.Project != task.Input.Project) {
		return false
	}
	// MODEL_GATEWAY 的 resource_ids 必须为空，模型只从锁定配置解析。
	// 任何选择器额外附带工具都不属于首批单模型授权范围。
	return len(sel) == 1 && sel[0].Kind == "MODEL" && sel[0].Resource == task.Config.Model &&
		len(sel[0].Tools) == 0
}

// 当前动作、精确任务授权及目标授权在同一主库语句中联查。
// 任一事实缺失、尚未生效、过期或撤销均不能返回正向决定。
// 授权版本是持久事实，不是根据来访 Token 的 expected_policy_revision 合成的结果。
// 配置标识之外还锁定模型版本、内容摘要、绑定以及发布世代，避免配置投影偏差。
// 完整关联键包含动作，不能误关联同一任务的领取授权；不存在跨项目或通道的通配授权。
// 一个声明中的三类有效期基于同一数据库时点，避免各自查询时的时间差。
// holder 证明或 audience 变化需要新的精确目标授权，不能继承原领取的目标使用权。
// 这里只读当前版本，不从日志或历史授权记录回退；撤权之后的重新发布由治理权威负责。
const currentModelAuthorization = `
 SELECT m.authorization_ref,m.policy_revision
 FROM task_runtime.background_model_authorizations m
 JOIN task_runtime.background_task_grants g USING
 (tenant,environment,lane,worker,action,employee,project,task_id,attempt_id,
  config_id,config_version,config_digest)
 JOIN task_runtime.background_worker_actions a USING (tenant,environment,lane,worker,action)
 WHERE m.tenant=$1 AND m.environment=$2 AND m.lane=$3 AND m.worker=$4 AND m.action=$5
 AND m.employee=$6 AND m.project=$7 AND m.task_id=$8 AND m.attempt_id=$9
 AND m.config_id=$10 AND m.config_version=$11 AND m.config_digest=$12
 AND m.claim_id=$13 AND m.epoch=$14 AND m.holder_proof=$15 AND m.audience=$16
 AND m.model_id=$17 AND m.model_version=$18 AND m.model_digest=$19 AND m.binding=$20 AND m.generation=$21
 AND a.revoked_at IS NULL AND a.valid_from<=statement_timestamp() AND a.valid_until>statement_timestamp()
 AND g.revoked_at IS NULL AND g.valid_from<=statement_timestamp() AND g.valid_until>statement_timestamp()
 AND m.revoked_at IS NULL AND m.valid_from<=statement_timestamp() AND m.valid_until>statement_timestamp()`

// AuthorizeRuntime 接入现有 Identity → Governance 内部验权契约。
// 只有显式发布的目标授权才能返回引用和版本；领取动作与任务 grant 本身都不够。
// 读取器不得回调锁定中的任务行，调用方必须先完成任务、claim、员工和发布 Fence 核验。
// 返回值仅代表当前治理策略的只读事实，不创建预算预占、调用槽或物理发送许可。
// Identity 会在收到决定后重验凭据，不能把本次结果缓存为带未来有效期的授权。
// 正式发布端必须以当前审批、资源使用权和撤权版本为依据写入，本组件没有发布权限。
func (s *PostgresBackgroundDispatch) AuthorizeRuntime(
	ctx context.Context, w WorkerPrincipal, task WorkerTaskScope, in RuntimeAuthorizationInput, sel []Selection,
) (RuntimeAuthorizationDecision, error) {
	var decision RuntimeAuthorizationDecision
	if !exactModelTarget(w, task, in, sel) {
		return decision, Forbidden
	}
	// singleModelBackground 已验证唯一 Fence 与模型一致，不能使用请求提供的绑定代次。
	ref, f := task.Config.Ref, task.Config.Fences[0]
	args := []any{w.Tenant, w.Environment, w.Lane, w.Worker, backgroundTargetAction,
		task.Owner.Employee, task.Input.Project, task.TaskID, task.AttemptID, ref.ID, ref.Version, ref.Digest,
		in.Claim, in.Epoch, in.Proof, in.Audience, f.Resource.ID, f.Resource.Version, f.Resource.Digest,
		f.Binding, f.Generation}
	err := s.readRow(ctx, w.Tenant, currentModelAuthorization, args, &decision.Authorization, &decision.Policy)
	// 成功执行查询但无匹配行代表已知拒绝；不暴露是哪个范围或哪层授权不匹配。
	if err == sql.ErrNoRows {
		return RuntimeAuthorizationDecision{}, Forbidden
	}
	// 上游不可用或返回损坏引用属于权威故障，不可当作授权不存在或继续使用旧结果。
	if err != nil || !id(decision.Authorization) || !id(decision.Policy) {
		return RuntimeAuthorizationDecision{}, PolicyDown
	}
	// 不追随调用方自报版本。治理版本变化后，旧凭据只能重新走授权及签发流程。
	if in.Phase != "ISSUE" && decision.Policy != in.ExpectedPolicy {
		return RuntimeAuthorizationDecision{}, Forbidden
	}
	return decision, nil
}
