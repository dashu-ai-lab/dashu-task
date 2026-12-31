package scheduler

// 本文件集中可领取筛选、受理时锁定档位、两档容量、就绪排序与分层公平。
// 领取只使用该尝试受理时锁定的档位和策略，不重新估档、不按请求形状切档。
// 两档各有不可外借的保留位，其余共享；组内按进入可领取状态的时间与稳定序号排序。
// 用量按「Worker 执行位 × 实际占用时长」以分层加权虚拟运行时间归集，不作 Token 预算。
// 公平状态持久化且重启不清零，空闲组不累积派发机会，不作真实压测或放行证据。
// 筛选、容量、排序与公平分层各自独立，不用同一字段形状推断另一层结论。
// 加急与等待保护均不越过上层份额、容量或当前授权，不改写受理时锁定的策略。
// 本文件只作开发线判定登记，不作责任域联签、真实联验或生产放行证据。

import (
	"sort"
	"time"
)

// CapacityTier 是受理时锁定的档位，领取阶段不重新估档。
type CapacityTier string

const (
	// TierLight 表示轻档，使用轻档保留位与共享容量。
	TierLight CapacityTier = "LIGHT"
	// TierHeavy 表示重档，使用重档保留位与共享容量。
	TierHeavy CapacityTier = "HEAVY"
)

// CapacityStep 是档位容量结论，只表达坐标，不扣位或释放执行位。
type CapacityStep string

const (
	// CapacityAllow 表示本档保留位或共享容量足以扣位。
	CapacityAllow CapacityStep = "ALLOW"
	// CapacityHold 表示保留位不可外借或共享容量不足，保持未决。
	CapacityHold CapacityStep = "HOLD"
)

// TierCapacity 是受理时锁定的档位容量登记，不随新候选重算。
type TierCapacity struct {
	Tier          CapacityTier // 受理时锁定的档位。
	Reserved      int64        // 本档不可外借的保留位。
	Shared        int64        // 两档共享容量。
	Used          int64        // 本档已占用容量。
	SharedUsed    int64        // 共享容量已占用量。
	LockedAtClaim bool         // 领取仍使用受理时锁定的档位与策略。
}

// tierCapacityStep 按本档保留位与共享容量给出结论，不外借其他档保留位。
// 档位或锁定事实缺失、占用量为负一律保持未决，不按请求形状重新估档。
// 共享容量只承接两档溢出，不因某档洪峰把另一档保留位改作共享位。
func tierCapacityStep(c TierCapacity) CapacityStep {
	if c.Tier != TierLight && c.Tier != TierHeavy || !c.LockedAtClaim || c.Used < 0 || c.SharedUsed < 0 {
		return CapacityHold
	}
	// 本档保留位用尽后只可动用共享容量，不外借另一档保留位。
	if c.Used < c.Reserved || c.SharedUsed < c.Shared {
		return CapacityAllow
	}
	return CapacityHold
}

// ReadinessStep 是候选筛选结论，命中就绪索引不代表有领取权。
type ReadinessStep string

const (
	// ReadinessCandidate 表示可进入本轮排序，仍需当前授权与租约通过。
	ReadinessCandidate ReadinessStep = "CANDIDATE"
	// ReadinessSkip 表示不适配或故障恢复中，本轮不参与排序。
	ReadinessSkip ReadinessStep = "SKIP"
	// ReadinessClose 表示授权或依据不可确认，关闭派发而非普通跳过。
	ReadinessClose ReadinessStep = "CLOSE"
)

// ReadinessFacts 是可领取筛选须分别确认的事实，不含令牌或任务正文。
type ReadinessFacts struct {
	ScopeMatches       bool // 租户、环境、泳道与可信主体一致。
	WorkerCapable      bool // 当前 Worker 能力适配该候选。
	TaskStateRunnable  bool // 任务状态允许领取。
	CurrentAuthorized  bool // 当前授权通过。
	LeaseValid         bool // 当前租约有效。
	ReadyIndexHit      bool // 命中就绪索引，不等于领取权。
	ApprovalWait       bool // 审批或依赖等待中。
	RecoveryInProgress bool // 故障恢复中，不混入新派发。
	AuthorityUnknown   bool // 授权结果或依据不可确认。
	Urgent             bool // 加急候选，不越过等待保护与上层份额。
	WaitProtected      bool // 普通任务已达到等待阈值并进入保护队列。
	QuotaKept          bool // 上层份额、容量与授权未被越过。
}

// readinessStep 按「作用域／能力／状态／授权／租约 → 就绪索引」给出结论。
// 命中就绪索引只是排序前提，审批依赖等待与故障恢复中的任务不参与本轮。
// 授权或依据不可确认直接关闭派发，不伪装成普通跳过或队列确空。
// 普通任务达到等待阈值后进入保护队列，优先于新到的加急任务。
func readinessStep(f ReadinessFacts) ReadinessStep {
	// 依据不可确认先关闭派发，不伪装成普通跳过或队列确空。
	if f.AuthorityUnknown {
		return ReadinessClose
	}
	if !f.ScopeMatches || !f.WorkerCapable || !f.TaskStateRunnable ||
		!f.CurrentAuthorized || !f.LeaseValid || !f.QuotaKept {
		return ReadinessSkip
	}
	if f.ApprovalWait || f.RecoveryInProgress || !f.ReadyIndexHit {
		return ReadinessSkip
	}
	// 加急洪峰下等待保护的普通任务优先于新到加急任务。
	if f.Urgent && f.WaitProtected {
		return ReadinessSkip
	}
	return ReadinessCandidate
}

// QueueEntry 是就绪索引中的候选坐标，不用 updated_at 作为排队依据。
// 就绪时间取进入可领取状态的时刻，不把准备开销或故障恢复时段算作排队时间。
// 稳定序号在同刻并列时决定次序，重启后仍可复现同一顺序。
type QueueEntry struct {
	ID       string    // 稳定候选标识，不随刷新变化。
	ReadyAt  time.Time // 进入可领取状态的时间，取自就绪索引。
	Sequence int64     // 稳定序号，同刻并列时决定次序。
}

// queueOrder 按就绪时间与稳定序号排序，不改写传入的候选切片。
// 排序结果只供本轮分批领取使用，不代表已取得领取权或容量位。
func queueOrder(entries []QueueEntry) []QueueEntry {
	out := append([]QueueEntry(nil), entries...)
	sort.Slice(out, func(i, j int) bool {
		if !out[i].ReadyAt.Equal(out[j].ReadyAt) {
			return out[i].ReadyAt.Before(out[j].ReadyAt)
		}
		return out[i].Sequence < out[j].Sequence
	})
	return out
}

// FairnessLevel 是同一共享池逐层选择使用方的层级。
// 未选中的层级不因子组数量更多而获得额外份额，层级不按报文字段形状推断。
type FairnessLevel string

const (
	// LevelOrganization 表示组织层，份额不随子组数量增加。
	LevelOrganization FairnessLevel = "ORGANIZATION"
	// LevelProject 表示项目层，只比较有可领取后代且未超配额的同级组。
	LevelProject FairnessLevel = "PROJECT"
	// LevelUser 表示用户层，同项目内单用户不独占。
	LevelUser FairnessLevel = "USER"
)

const (
	organizationWeight = 1 // 组织层加权虚拟运行时间权重。
	projectWeight      = 2 // 项目层加权虚拟运行时间权重。
	userWeight         = 4 // 用户层加权虚拟运行时间权重。
)

// FairnessStep 是分层公平结论，只表达所选层级或封闭原因。
type FairnessStep string

const (
	// FairnessSelect 表示按选定层级比较同级公平基线。
	FairnessSelect FairnessStep = "SELECT"
	// FairnessHold 表示事实未齐，不新建派发机会。
	FairnessHold FairnessStep = "HOLD"
	// FairnessSeal 表示用量口径被替代或空闲组累积机会，一律封闭。
	FairnessSeal FairnessStep = "SEAL"
)

// FairnessFacts 是分层公平须分别确认的权威事实，不含用量账本正文。
// 各层只比较有可领取后代且未超配额的同级分组，空闲组从当前基线参与。
// 用量领取时预记、运行中校正、释放时结清，重启不从零重算。
type FairnessFacts struct {
	RunnableDescendants bool          // 有可领取后代任务且未超配额。
	Level               FairnessLevel // 本次选择的层级。
	BaselineKept        bool          // 从所属同级当前公平基线参与竞争。
	PersistentState     bool          // 公平状态持久化且重启不清零。
	UsageIsSlotDuration bool          // 用量按执行位与实际占用时长归集。
	UsageIsClaimCount   bool          // 是否以领取次数替代资源用量。
	UsageForTokenBudget bool          // 是否把用量用于 Token 预算或收费账本。
	IdleCredit          bool          // 是否让空闲组累积派发机会。
	SubgroupsAdded      bool          // 是否以增加子组数量扩大上层份额。
	PrebookedOnClaim    bool          // 领取时预记、运行中校正、释放时结清。
}

// fairnessChoice 按组织 → 项目 → 用户逐层选择，并守住用量口径。
// 组织层份额不随单组织批量提交或多建项目扩大，同项目内单用户不独占。
// 事实不全保持未决，不新建派发机会、不以领取次数替代资源用量。
func fairnessChoice(f FairnessFacts) FairnessStep {
	// 领取次数、Token 预算、空闲机会或增加子组扩大份额一律封闭。
	if f.UsageIsClaimCount || f.UsageForTokenBudget || f.IdleCredit || f.SubgroupsAdded {
		return FairnessSeal
	}
	// 基线、持久化状态、预记校正与执行位时长口径缺一不可。
	if !f.RunnableDescendants || !f.BaselineKept || !f.PersistentState ||
		!f.UsageIsSlotDuration || !f.PrebookedOnClaim {
		return FairnessHold
	}
	if f.Level != LevelOrganization && f.Level != LevelProject && f.Level != LevelUser {
		return FairnessHold
	}
	return FairnessSelect
}

// weightedRuntime 按执行位、实际占用时长与层级权重归集虚拟运行时间。
// 只用于同一共享池的公平比较，不作 Token 预算、收费或排队依据。
// 权重随层级递增，未知层级按组织层基线处理，不补造新的权重档。
func weightedRuntime(slots int64, occupied time.Duration, level FairnessLevel) int64 {
	if slots <= 0 || occupied <= 0 {
		return 0
	}
	weight := int64(organizationWeight)
	switch level {
	case LevelProject:
		weight = projectWeight
	case LevelUser:
		weight = userWeight
	}
	return slots * int64(occupied/time.Millisecond) * weight
}
