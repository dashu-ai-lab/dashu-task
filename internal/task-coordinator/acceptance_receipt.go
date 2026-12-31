package taskcoordinator

// 本文件集中受理回执的读坐标与未知查证顺序，不承载受理事务、执行状态或路由注册。
// 完整可信 202 只表示持久受理，按原 task_id 直读原任务，不先轮询 operation_id。
// getTaskOperation 是应用动作级独立读权的受理结果查询，与实际执行结果分离；
// Location 不授予读权，宿主独立读受众仍待 C01 确认，不新增凭据档案。
// 未知优先查获权的原操作；无可用原操作时仅在可信窗口内按原键与原报文查证。
// 窗口未知或届满保持未决；C02_WINDOW 仍 GATE_PENDING，不开放窗外查证或新入口。
// 标准流程按 201 + Flow 契约定位已创建实例，复用本地协调受理，不走普通 startTask HTTP。
// 本文件只作开发线定位与顺序登记，不作联签、真实联验或生产放行证据。

import (
	"net/http"
	"time"
)

const (
	actionTaskRead      = "task.read"                        // 原任务独立读权，与操作读权分开判定。
	actionOperationRead = "task.operation.read"              // 受理操作独立读权，不复用提交凭据。
	pathTasks           = "/internal/v1/tasks/"              // 原任务详情入口，按 task_id 直读。
	pathTaskOperations  = "/internal/v1/task-operations/"    // 操作权威查询入口，仅定位不授读权。
	pathFlowInstances   = "/internal/v1/workflow-instances/" // 流程实例入口，201 定位可读对象。
	statusQueued        = "QUEUED"                           // 持久受理回执状态，不表示执行完成。
	statusAccepted      = "ACCEPTED"                         // 已受理的持久回执状态，同样不表示执行完成。
)

// VerificationStep 是受理未知时的查证结论，只表达坐标，不执行查证或写命令。
type VerificationStep string

const (
	// StepOriginalOperation 优先查询获权的原操作，不先按原键重建。
	StepOriginalOperation VerificationStep = "ORIGINAL_OPERATION"
	// StepOriginalKey 仅在可信窗口内按原键与原报文查证，不开放窗外查证。
	StepOriginalKey VerificationStep = "ORIGINAL_KEY"
	// StepUndecided 窗口未知或届满保持未决，不换键、不重新受理。
	StepUndecided VerificationStep = "UNDECIDED"
)

// UnknownVerification 是应答未知时的查证坐标登记，不承载令牌、原文或写命令。
type UnknownVerification struct {
	Operation           string    // 原操作 ID，仅作优先查证坐标，不授予读权。
	OperationAuthorized bool      // 原操作是否已获独立读权，未获权即无可用原操作。
	Key                 string    // 原幂等键，换键不参与查证。
	Digest              string    // 原报文规范化摘要，异参不参与查证。
	WindowKnown         bool      // 可信窗口是否已知，未知时保持未决。
	Expires             time.Time // 可信窗口截止时刻，只在窗口已知时有意义。
	Now                 time.Time // 现时读取时刻，不取自请求自报值。
}

// taskOperationLocation 只生成操作权威查询入口，不授予操作读权。
// 地址只用于定位受理操作，查询前仍须按 actionOperationRead 现时验权。
// 不把提交阶段的凭据、Idempotency-Key 或请求路径当作读权来源。
func taskOperationLocation(operation string) string {
	return pathTaskOperations + operation
}

// acceptanceReadCoordinate 核对完整可信 202 并给出按原 task_id 直读的唯一坐标。
// 不完整、标识互换、写成终态或 Location 错指时按已登记码失败关闭，不补造回执。
func acceptanceReadCoordinate(v Accepted, location string) (string, error) {
	// 任务与操作是两类标识，缺一或互换都不构成完整可信回执。
	if !id(v.Task) || !id(v.Operation) || v.Task == v.Operation {
		return "", Invalid
	}
	// 持久受理状态按正式契约取 QUEUED／ACCEPTED，终态由权威证据另行推进。
	if !acceptanceReceiptStatus(v.Status) || terminal(v.Status) {
		return "", Invalid
	}
	// Location 与回执操作一致，防止把任务地址冒充操作查询入口。
	if location != taskOperationLocation(v.Operation) {
		return "", Invalid
	}
	return pathTasks + v.Task, nil
}

// acceptanceReceiptStatus 只认可 TaskAccepted 的两种持久受理状态。
// 零值、执行终态与其他状态一律不按完整可信回执放行。
func acceptanceReceiptStatus(status string) bool {
	return status == statusQueued || status == statusAccepted
}

// unknownVerification 按「获权原操作 → 窗口内原键原报文 → 未决」给出唯一查证坐标。
// 窗口未知、届满、坐标缺失或畸形一律未决，不新建第二根任务、不开放窗外查证。
func unknownVerification(v UnknownVerification) VerificationStep {
	// 获权原操作优先于任何按键查证，不因窗口状态改变顺序。
	if v.OperationAuthorized && id(v.Operation) {
		return StepOriginalOperation
	}
	// 窗口未知、缺时钟或已届满一律未决，不外推窗外查证结论。
	if !v.WindowKnown || v.Expires.IsZero() || v.Now.IsZero() || !v.Now.Before(v.Expires) {
		return StepUndecided
	}
	// 原键与原报文摘要须同时合法，异参只保留未决不重放写命令。
	if !keyPattern.MatchString(v.Key) || !digestPattern.MatchString(v.Digest) {
		return StepUndecided
	}
	return StepOriginalKey
}

// flowCreation 按 201 + Flow 契约返回已创建实例的可读定位，不另造回执字段。
// 定位不注册 startFlow 路由、不调用普通 startTask HTTP、不替代本地协调受理。
// 201 只证明流程实例持久创建，绑定与丢回执恢复仍分别核验。
func flowCreation(instance string) (int, string, error) {
	// Flow 的 data 字段以正式分册为准，此处只给 Location 与状态，不推导 Schema。
	if !id(instance) {
		return 0, "", Invalid
	}
	return http.StatusCreated, pathFlowInstances + instance, nil
}
