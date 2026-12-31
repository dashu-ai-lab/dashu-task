package taskcoordinator

// 本文件集中 WAIT／UNKNOWN／SAFE 恢复裁决与 SAFE 恢复事务的准入判定。
// WAIT 不证明失败或停止；UNKNOWN 不证明未执行且进入 RECONCILING，保留原调用及计量事实。
// SAFE 须带权威隔离与恢复证据，重新校验任务状态、授权及容量，并与取消串行。
// 同一事务退役旧领取、递增 epoch、创建新领取；新领取不复用旧委托、门禁或沙箱。
// 不换键补发、不清空 journal、不按零用量释放预算，不以本地状态复位代替权威证据。
// 本文件只作开发线判定登记，不作联签、真实联验或生产放行证据。

// RecoveryVerdict 是权威恢复裁决的三态，零值不得当作 SAFE 或已停止。
type RecoveryVerdict string

const (
	// VerdictWait 表示隔离或证据未就绪，不证明失败或停止。
	VerdictWait RecoveryVerdict = "WAIT"
	// VerdictUnknown 表示外部副作用不确定，进入待核对并保留原调用及计量事实。
	VerdictUnknown RecoveryVerdict = "UNKNOWN"
	// VerdictSafe 表示隔离及恢复证据可信，仍须重新校验状态、授权与容量。
	VerdictSafe RecoveryVerdict = "SAFE"
)

// RecoveryAdmission 是恢复准入结论，只表达坐标，不执行恢复事务或取消。
type RecoveryAdmission string

const (
	// AdmissionHold 表示保持未决、不新建领取，调用方自行解除限制也一律拒绝。
	AdmissionHold RecoveryAdmission = "HOLD"
	// AdmissionReconcile 表示 UNKNOWN 进入待核对，按原调用标识查证。
	AdmissionReconcile RecoveryAdmission = "RECONCILING"
	// AdmissionSafe 表示允许同一事务退役旧领取、推进 epoch 并创建新领取。
	AdmissionSafe RecoveryAdmission = "SAFE_RECOVERY"
)

// RecoveryFacts 是 SAFE 恢复前须分别确认的权威事实登记，不含令牌或敏感原文。
type RecoveryFacts struct {
	Verdict                RecoveryVerdict // 权威恢复裁决，三态之一。
	EvidenceConfirmed      bool            // 权威隔离与恢复证据已确认。
	IsolationConfirmed     bool            // 旧纪元已永久围栏、外部执行已隔离。
	TaskStateRechecked     bool            // 任务状态已重新校验。
	AuthorizationRechecked bool            // 当前授权已重新校验。
	CapacityRechecked      bool            // 容量已重新校验。
	CancelIntent           bool            // 取消意图存在时优先禁止新执行。
	SameTransaction        bool            // 退役／推进／创建在同一事务内完成。
	EpochAdvances          bool            // 新领取递增 epoch，不复用旧纪元。
	FreshDelegation        bool            // 新委托／门禁／沙箱独立取得，不复用旧资产。
	OriginalKeyKept        bool            // 原调用标识与 journal 保留，不换键补发、不清空。
	UsageFactsKept         bool            // 计量事实保留，不按零用量释放预算。
}

// recoveryVerdict 核对权威裁决与确切证据引用，未知状态一律失败关闭。
// WAIT 携带引用视为伪造停止证据；UNKNOWN 与 SAFE 缺确切引用按已登记依赖错误拒绝。
func recoveryVerdict(decision RecoveryEvidence) (RecoveryVerdict, error) {
	// 裁决状态只取权威三态，零值与超时都不得推断为 SAFE。
	switch RecoveryVerdict(decision.State) {
	case VerdictWait:
		if decision.Reference != "" {
			return "", PolicyDown
		}
		return VerdictWait, nil
	case VerdictUnknown, VerdictSafe:
		if !id(decision.Reference) {
			return "", PolicyDown
		}
		return RecoveryVerdict(decision.State), nil
	default:
		// 未登记裁决状态按已登记依赖错误失败关闭，不回落 WAIT。
		return "", PolicyDown
	}
}

// recoveryAdmission 按「原键与计量事实 → UNKNOWN 待核对 → SAFE 准入」给出结论。
// 取消意图、WAIT 或缺任一 SAFE 事实一律保持未决，不以本地状态复位代替权威证据。
func recoveryAdmission(f RecoveryFacts) RecoveryAdmission {
	// 换键补发、清空 journal 或按零用量释放预算先失败关闭。
	if !f.OriginalKeyKept || !f.UsageFactsKept {
		return AdmissionHold
	}
	// UNKNOWN 与取消争抢仍按原调用标识查证，不据本地状态复位。
	if f.Verdict == VerdictUnknown {
		return AdmissionReconcile
	}
	if f.Verdict == VerdictWait || f.CancelIntent || !f.EvidenceConfirmed {
		return AdmissionHold
	}
	// SAFE 与取消串行：证据、状态、授权、容量与同事务围栏须分别成立。
	// 新领取不复用旧委托、门禁或沙箱，旧纪元围栏与容量须现时确认。
	if f.Verdict == VerdictSafe && f.IsolationConfirmed && f.TaskStateRechecked &&
		f.AuthorizationRechecked && f.CapacityRechecked && f.SameTransaction &&
		f.EpochAdvances && f.FreshDelegation {
		return AdmissionSafe
	}
	// 任一事实未齐保持未决，等待权威证据而不新建领取。
	return AdmissionHold
}
