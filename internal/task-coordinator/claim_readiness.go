package taskcoordinator

// 本文件集中领取唯一性、租约围栏、领取内事件编号与 READY 执行事实的判定。
// one_current_task_claim 只对 retired_at IS NULL 的同一根任务唯一；租约到期不自动退役。
// 领取确认不等于执行开始，正常确认领取启动续租并直接上报 STARTED，不强制先查原领取。
// STARTED 固定为领取内序号 1，PROGRESS 从 2 起按同一领取连续接纳。
// 实际提交用户指令须在 READY、当前授权及租约均通过后，READY 不新增公开 Task.status。
// 本文件只作开发线判定登记，不作联签、真实联验或生产放行证据。

const (
	eventStarted        = "STARTED"  // 领取内首个事件，序号固定为 1。
	eventProgress       = "PROGRESS" // 领取内后续事件，从序号 2 起连续。
	firstEventSequence  = 1          // STARTED 的领取内上报序号。
	firstProgressNumber = 2          // PROGRESS 的最小领取内上报序号。
	stageReady          = "READY"    // 执行方就绪事实，不对外作为任务状态枚举。
)

// ClaimFenceStep 是租约到期后的围栏结论，只表达坐标，不退役领取或创建运行。
type ClaimFenceStep string

const (
	// FenceContinue 表示租约有效，维持既有围栏与领取内编号空间。
	FenceContinue ClaimFenceStep = "CONTINUE"
	// FenceHold 表示租约到期而隔离／停止证据未就绪，保留领取记录并禁止旧资格新副作用。
	FenceHold ClaimFenceStep = "HOLD"
	// FenceCheck 表示证据就绪后按权威查证决定恢复或退役，不由租约到期自动推断。
	FenceCheck ClaimFenceStep = "CHECK"
)

// InstructionStep 是用户指令提交前的判定结论，只表达是否放行，不提交指令。
type InstructionStep string

const (
	// StepRequireStarted 表示领取确认后仍须由事件接纳事务核验 STARTED。
	StepRequireStarted InstructionStep = "REQUIRE_STARTED"
	// StepAllowInstruction 表示 READY、当前授权与租约均通过后才可提交指令。
	StepAllowInstruction InstructionStep = "ALLOW_INSTRUCTION"
	// StepHoldInstruction 表示任一事实未齐，保持未决、不提前提交、不预占用量。
	StepHoldInstruction InstructionStep = "HOLD_INSTRUCTION"
)

// ClaimReadiness 是领取确认到可执行之间的事实登记，不含令牌或用户指令原文。
type ClaimReadiness struct {
	ClaimConfirmed  bool // 领取确认已持久，不等于 RUNNING 起点。
	StartedAccepted bool // STARTED 已被事件接纳事务核验。
	CurrentClaim    bool // 当前领取、纪元与持有者匹配。
	Authorization   bool // 当前授权通过。
	LeaseValid      bool // 租约在有效期内。
	Ready           bool // 执行方 READY 事实，不写入公开 Task.status。
}

// claimLeaseFence 按租约与隔离证据给出围栏结论。
// 到期不自动退役、不新建领取、不释放执行位；证据就绪只开放权威查证。
func claimLeaseFence(leaseExpired, isolationReady bool) ClaimFenceStep {
	if !leaseExpired {
		return FenceContinue
	}
	if isolationReady {
		return FenceCheck
	}
	return FenceHold
}

// claimEventSequence 核对领取内独立编号空间，跳号或跨领取复用序号一律拒绝。
func claimEventSequence(previous, sequence int64, kind string) error {
	// 同键重放与旧纪元上报走原坐标查证，不在此处推进任务快照或事件序号。
	if sequence != previous+firstEventSequence {
		return Conflict
	}
	if previous == 0 && kind != eventStarted {
		return Conflict
	}
	if previous >= firstProgressNumber-1 && kind == eventStarted {
		return Conflict
	}
	if kind != eventStarted && kind != eventProgress {
		return Invalid
	}
	return nil
}

// instructionStep 按「领取确认 → STARTED 核验 → READY／授权／租约」给出提交结论。
func instructionStep(f ClaimReadiness) InstructionStep {
	// 领取确认不预占用量、不提前提交用户指令，先等 STARTED 被事务接纳。
	if !f.ClaimConfirmed || !f.StartedAccepted {
		return StepRequireStarted
	}
	if f.CurrentClaim && f.Authorization && f.LeaseValid && f.Ready {
		return StepAllowInstruction
	}
	return StepHoldInstruction
}
