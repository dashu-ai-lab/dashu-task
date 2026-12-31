package taskcoordinator

// 本文件登记未冻结候选与门禁的代码侧清单，与 docs/gate-pending.md 一一对应。
// 清单只描述登记状态，不代表责任域签认、契约冻结、真实联验或生产放行。
// 技术方案文档定目标行为，评审状态清单定状态；代码只作适配，不反推规范。
// 静态校验、隔离测试与严格校验都不得把任一候选提级为已启用。
// 移交不等于解除，也不等于启用；新增候选须在台账、代码清单与断言三处同步落地。

// GatePendingStatus 是门禁台账的固定状态值，任何单独改写都视为越权提级。
const GatePendingStatus = "GATE_PENDING"

// CandidateID 是未冻结候选的稳定标识，用于台账与断言对齐。
type CandidateID string

// 11 组门禁与静态检查输出的 11 组 GATE_PENDING 逐组对应。
// 标识集中声明，避免在多处以字符串字面量散落；不携带路由或装配函数。
const (
	// 跨宿主适配、计划权限与全域覆盖三组。
	CandidateA08R       CandidateID = "A08_R"              // 跨宿主 HTTP 适配未联签，不挂载。
	CandidateSchedule8  CandidateID = "SCHEDULE_ACTIONS_8" // 计划 8 项权限动作待联合登记。
	CandidateA0Coverage CandidateID = "A0_COVERAGE"        // 成果全域覆盖未冻结，静态对照不提级。
	// 原窗口、契约冻结、材料投影与额度预检四组。
	CandidateC02Window CandidateID = "C02_WINDOW"          // 原轮询／窗外查证待 C02 签认。
	CandidateA14Freeze CandidateID = "A14_FREEZE"          // 成果决定查证契约仍阻止冻结。
	CandidateMaterial  CandidateID = "MATERIAL_PROJECTION" // 材料来源投影不挂载、不替代权威。
	CandidateQuota     CandidateID = "QUOTA_PRECHECK"      // 额度预检不注册、不代计量判定。
	// 协调权限、计量交接、Worker 目标档与工作流权限四组。
	CandidateA14Action1 CandidateID = "A14_ACTION_1"        // 协调稿 1 项权限动作未登记。
	CandidateMetering11 CandidateID = "METERING_HANDOFF_11" // 计量交接 11 项动作不登记。
	CandidateWorkerV1   CandidateID = "WORKER_TARGET_V1"    // Worker 目标档五项不并挂切档。
	CandidateWorkflow5  CandidateID = "WORKFLOW_DEBUG_5"    // 工作流 5 项权限动作不注册。
)

// Candidate 是一条候选登记：状态固定且默认关闭。
// 结构体不含可写开关，避免调用方在运行时改变候选状态。
type Candidate struct {
	ID      CandidateID // 稳定标识，与门禁台账及断言三处同步。
	Status  string      // 固定取 GatePendingStatus，单独改写视为越权提级。
	Enabled bool        // 零值 false 表示默认关闭，不含可写开关。
}

// candidates 是唯一代码侧登记源，新增候选须同步 docs/gate-pending.md。
// 所有条目的 Enabled 取零值 false，即候选一律默认关闭。
// 状态列统一取固定常量，表内不保存路由或装配函数。
var candidates = [...]Candidate{
	{ID: CandidateA08R, Status: GatePendingStatus},
	{ID: CandidateSchedule8, Status: GatePendingStatus},
	{ID: CandidateA0Coverage, Status: GatePendingStatus},
	{ID: CandidateC02Window, Status: GatePendingStatus},
	{ID: CandidateA14Freeze, Status: GatePendingStatus},
	{ID: CandidateMaterial, Status: GatePendingStatus},
	{ID: CandidateQuota, Status: GatePendingStatus},
	{ID: CandidateA14Action1, Status: GatePendingStatus},
	{ID: CandidateMetering11, Status: GatePendingStatus},
	{ID: CandidateWorkerV1, Status: GatePendingStatus},
	{ID: CandidateWorkflow5, Status: GatePendingStatus},
}

// gateGroupCount 是台账与代码清单共同要求的门禁组数。
const gateGroupCount = 11

// Candidates 返回登记表副本，调用方修改副本不得影响默认关闭状态。
func Candidates() []Candidate {
	out := make([]Candidate, len(candidates))
	copy(out, candidates[:])
	return out
}

// CandidateEnabled 只按登记状态取默认关闭结论，忽略显式启用请求。
// 未登记标识一律失败关闭，不以配置或请求形状放通候选。
func CandidateEnabled(id CandidateID, requested bool) bool {
	// 显式启用请求不参与判定，避免调用方绕过台账状态。
	_ = requested
	for _, candidate := range candidates {
		if candidate.ID == id && candidate.Status == GatePendingStatus {
			return candidate.Enabled
		}
	}
	return false
}

// CandidateRoutes 固定返回空集合：候选默认关闭时不注册任何入口。
func CandidateRoutes() []string {
	return nil
}
