package scheduler

// 本文件集中容量占用、领取记录与公平预记的原子占位及执行位释放判定。
// 三者在同一任务运行库事务提交并按原领取键重放，锁外取得在线授权且提交时复核。
// 原 registration_ref、revision、slot_ref 与契约档原子锁定，跨实例重复申报一律拒绝。
// 旧占位仅按可信 RELEASED 释放；租约到期、Pod 删除受理或节点失联不提前释放执行位。
// 结论只表达可否扣位或释放，不持队列锁等待远端调用、不改写原持久绑定。
// 未确认回收保持执行位占用，走停止核对或安全恢复而非超时即已停止。
// 本文件只作开发线判定登记，不作责任域联签、真实联验或生产放行证据。

// SlotStep 是原子占位与执行位释放的唯一结论，不扣位或写运行库。
type SlotStep string

const (
	// SlotOccupy 表示事实齐备，允许在同一事务原子扣位。
	SlotOccupy SlotStep = "OCCUPY"
	// SlotHold 表示事实未齐或依据不可确认，保持占用、不提前释放。
	SlotHold SlotStep = "HOLD"
	// SlotRelease 表示只在可信 RELEASED 证据下释放原执行位。
	SlotRelease SlotStep = "RELEASE"
	// SlotSeal 表示按形状切档、缺头或验权失败回退等越界行为，立即封闭。
	SlotSeal SlotStep = "SEAL"
)

// SlotFacts 是原子占位与释放须分别确认的权威事实，不含凭据或任务正文。
// 替位依据、锁定坐标与回收证据分列，任一缺失不合成另一类事实。
type SlotFacts struct {
	SameTransaction          bool // 容量占用、领取记录与公平预记同事务提交。
	OriginalClaimKey         bool // 按原领取键重放，不换键重复申报。
	RegistrationLocked       bool // 原 registration_ref 已原子锁定。
	RevisionLocked           bool // 原 revision 已原子锁定且未变化。
	SlotRefLocked            bool // 原 slot_ref 已原子锁定。
	TierLocked               bool // 原契约档已原子锁定。
	AuthorizationOutsideLock bool // 在线授权结果在队列锁之外取得。
	AuthorizationRechecked   bool // 提交时复核在线授权结果。
	DuplicateDeclaration     bool // 跨实例或多 Worker 对同一节点重复申报。
	PreflightExpired         bool // 容量预检已过期。
	TrustedFirstRegistration bool // P0_BG 五项按可信首次登记替位。
	OriginalBindingKept      bool // 或按原持久绑定替位，不按请求形状。
	ShapeSelectedTier        bool // 按请求形状决定档位替位。
	MissingHeaderFallback    bool // 缺头时回退基础档。
	VerificationFailFallback bool // 验权失败时回退基础档。
	DualHandlerMounted       bool // 同路径同时挂载两个处理器。
	LeaseExpired             bool // 租约到期但未取得可信回收证据。
	PodDeletionAccepted      bool // Pod 删除受理但未取得可信回收证据。
	NodeUnreachable          bool // 节点失联但未取得可信回收证据。
	PreparationFailed        bool // 准备失败，准备开销不作排队时间。
	TrustedReleased          bool // 已取得可信 RELEASED 证据。
}

// slotAdmission 按「契约档红线 → 原子锁定 → 授权复核 → 回收证据」给出结论。
// 同一容量池内原子扣位，独立容量池并行且只在本池协调，不跨池争抢。
// 预检过期拒绝新领取，旧占位状态不由本地计时或请求自报结果复位。
func slotAdmission(f SlotFacts) SlotStep {
	// 按形状切档、缺头或验权失败回退基础档、并挂双处理器一律封闭。
	if f.ShapeSelectedTier || f.MissingHeaderFallback || f.VerificationFailFallback || f.DualHandlerMounted {
		return SlotSeal
	}
	// 五项替位只认可信首次登记或原持久绑定，二者不可凭请求形状补造。
	if !f.TrustedFirstRegistration && !f.OriginalBindingKept {
		return SlotHold
	}
	// 重复申报、预检过期或锁外授权／提交复核缺失保持未决。
	if f.DuplicateDeclaration || f.PreflightExpired ||
		!f.AuthorizationOutsideLock || !f.AuthorizationRechecked {
		return SlotHold
	}
	// 同事务、原领取键与四坐标锁定缺一不可，不跨实例重复扣位。
	if !f.SameTransaction || !f.OriginalClaimKey || !f.RegistrationLocked ||
		!f.RevisionLocked || !f.SlotRefLocked || !f.TierLocked {
		return SlotHold
	}
	// 超时不等于已停止：租约到期、Pod 删除受理、节点失联或准备失败不提前释放。
	if f.LeaseExpired || f.PodDeletionAccepted || f.NodeUnreachable || f.PreparationFailed {
		return SlotHold
	}
	// 旧占位只按可信 RELEASED 释放，其余仍走停止核对或安全恢复。
	if f.TrustedReleased {
		return SlotRelease
	}
	return SlotOccupy
}
