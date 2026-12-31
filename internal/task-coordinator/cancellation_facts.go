package taskcoordinator

// 本文件集中取消三事实的判定，不承载取消事务、派发执行或计量账本写入。
// 取消请求先阻止新副作用，经停止确认与未决结果核对后才确认取消终态。
// 执行方已停止、任务取消终态、计量已结算 MUST 作为三个独立事实分别判定。
// 取消受理不等于停止或计量结清，未知用量不得按零结算或释放预算。
// 工作流未绑定运行时按原尝试查派发事实，不以无 Harness 领取记录证明 Engine 未启动。
// 本文件只作开发线判定登记，不作联签、真实联验或生产放行证据。

const (
	statusCancelled       = "CANCELLED"        // 任务取消终态，只由三事实确认后推进。
	statusCancelRequested = "CANCEL_REQUESTED" // 取消请求中，不显示已取消、不新派发。
	statusReconciling     = "RECONCILING"      // 执行事实未决的待核对状态。
	dispatchFactSeparator = "/"                // 派发事实键坐标分隔符，不表示 HTTP 路径。
)

// CancellationFact 是单个取消事实的判定状态，零值即未知，不得误当已确认。
type CancellationFact int

const (
	// FactUnknown 表示该事实未经权威确认，须按原标识查证。
	FactUnknown CancellationFact = iota
	// FactConfirmed 表示该事实已由权威证据确认。
	FactConfirmed
	// FactDenied 表示该事实已确认不成立，不得写成已确认或终态。
	FactDenied
)

// CancellationFacts 是三个独立事实与计量用量登记，任一未知不得写成已确认。
type CancellationFacts struct {
	ExecutionStopped CancellationFact // 执行方已停止，不由领取记录推定。
	TaskCancelled    CancellationFact // 任务取消终态已持久，取消受理不等于终态。
	MeteringSettled  CancellationFact // 计量已结算，未知用量不按零结算。
	UsageKnown       bool             // 计量用量是否由权威快照确认。
}

// cancellationOutcome 三事实均确认且用量已知时才给出取消终态。
// 执行事实未决进待核对，其余保持取消请求中；判定结论不展示已取消、不触发新派发。
func cancellationOutcome(f CancellationFacts) (string, string) {
	// 三事实须分别确认，任一未知或未成立都不推进终态。
	if f.ExecutionStopped == FactConfirmed && f.TaskCancelled == FactConfirmed &&
		f.MeteringSettled == FactConfirmed && f.UsageKnown {
		return statusCancelled, statusCancelled
	}
	// 执行事实不确定是待核对，不能用取消受理掩盖在途副作用。
	if f.ExecutionStopped == FactUnknown {
		return statusReconciling, statusCancelRequested
	}
	return statusCancelRequested, statusCancelRequested
}

// cancellationSettlement 只在计量事实与用量都确认时给出可结算结论。
// 未知用量返回已登记 Unknown 码，不按零结算、不释放预算、不补发计量。
func cancellationSettlement(f CancellationFacts) error {
	if f.MeteringSettled != FactConfirmed || !f.UsageKnown {
		return Unknown
	}
	return nil
}

// workflowDispatchCoordinate 生成按原任务与原尝试查派发事实的键坐标。
// 只对应 task_runtime.workflow_version_dispatches 的 (task_id, attempt_id) 事实键，
// 不生成 HTTP 入口、不证明 Engine 未启动、不关闭整次尝试或开放新派发。
func workflowDispatchCoordinate(task, attempt string) (string, error) {
	// 工作流取消查证须绑定原尝试，不能只凭 task_id 或缺领取记录推断。
	if !id(task) || !id(attempt) {
		return "", Invalid
	}
	return task + dispatchFactSeparator + attempt, nil
}
