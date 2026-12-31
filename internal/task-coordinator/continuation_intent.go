package taskcoordinator

// 本文件集中同轮送审意图与一次有效续办的判定，不承载受理事务、审批权威或运行派发。
// 续办意图绑定原任务、当前业务阶段与确切获准版本，送审占用同轮唯一意图。
// 待办按当前办理资格投影；重复或迟到决议、旧决议、超时、撤权及取消不生成第二次续办。
// 原等待仍在只推进原 run_id，原运行未知只按原键查证、不新开运行。
// W3 活动分支消费与 W1 增量不启用；候选仍默认关闭，不扩大接口范围。
// 本文件只作开发线判定登记，不作联签、真实联验或生产放行证据。

const actionTaskContinue = "task.continue" // 续办独立命令空间，不与普通新建共用键域。

// ContinuationStep 是续办判定结论，只表达坐标，不执行审批或写命令。
type ContinuationStep string

const (
	// StepAdvanceOriginalRun 原等待仍在时只推进已确认的原运行。
	StepAdvanceOriginalRun ContinuationStep = "ADVANCE_ORIGINAL_RUN"
	// StepOnce 是同轮唯一意图下的一次有效续办。
	StepOnce ContinuationStep = "ONCE_CONTINUATION"
	// StepHold 表示事实未齐或结果未知，保持未决不默认通过。
	StepHold ContinuationStep = "HOLD"
)

// SubmissionIntent 是同轮送审意图的事实登记，不含令牌、决议原文或写命令。
type SubmissionIntent struct {
	Round           string // 同轮唯一意图标识，重复决议不生成第二次续办。
	Stage           string // 当前业务阶段，旧阶段决议不生效。
	ApprovedVersion string // 确切获准版本，不以最新版本替代。
	Version         string // 本次材料版本，须与获准版本一致。
	CurrentTodo     bool   // 待办是否按当前办理资格投影。
	OldTodoClosed   bool   // 旧待办是否已由审批权威关闭。
	OldDecisionVoid bool   // 审批权威是否确认旧审批不可决策。
	DecisionFresh   bool   // 决议是否未迟到、未超时、未撤权、未取消。
	WaitingRunID    string // 原运行仍在等待时的原运行标识。
	KnownRunID      string // 权威确认的原运行标识，未知时不得新开运行。
}

// continuationVersionMatches 只接受当前阶段的确切获准版本，禁止补造版本。
func continuationVersionMatches(v SubmissionIntent) bool {
	// 同轮意图、阶段、版本与当前办理资格缺一都不构成完整新版。
	if !id(v.Round) || !id(v.Stage) || !id(v.ApprovedVersion) || v.Version != v.ApprovedVersion {
		return false
	}
	return v.CurrentTodo && v.OldTodoClosed && v.OldDecisionVoid && v.DecisionFresh
}

// continuationOutcome 按「原等待只推进原运行 → 一次有效续办 → 保持未决」给出结论。
// 原运行未知不新开运行；任何事实未齐、旧决议、迟到或撤权都不默认通过。
func continuationOutcome(v SubmissionIntent) ContinuationStep {
	// 原运行仍在等待时只按已确认的原标识推进，不另开运行或图外阶段审批。
	if v.WaitingRunID != "" {
		if v.KnownRunID == v.WaitingRunID && continuationVersionMatches(v) {
			return StepAdvanceOriginalRun
		}
		return StepHold
	}
	if continuationVersionMatches(v) {
		return StepOnce
	}
	return StepHold
}
