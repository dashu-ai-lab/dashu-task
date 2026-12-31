package scheduler

// 本文件集中按就绪索引与稳定游标分批领取的边界判定。
// 跳过不适配当前 Worker 的候选，一批耗尽不宣称队列为空。
// 候选超过一批上限仍可出队，独立容量池并行且只在同一容量池协调扣位。
// 锁外取得在线授权结果并于提交时复核，授权失败或依据不可确认关闭派发。
// 不持队列锁等待远端调用，重启后公平进度不丢失，不作真实压测或放行证据。
// 候选规模只影响批次数量，不改变本轮是否领取的结论。
// 跳过不适配候选属于本轮继续，不得写成授权失败或队列确空。
// 本文件只作开发线判定登记，不作责任域联签、真实联验或生产放行证据。

const maxCandidateBatch = 1000 // 单批候选上限，超过上限继续下一批而非拒绝整轮。

// PullStep 是分批领取的边界结论，只表达坐标，不扣位或调用远端。
type PullStep string

const (
	// PullBatch 表示继续按稳定游标分批领取，跳过不适配候选。
	PullBatch PullStep = "BATCH"
	// PullHold 表示事实未齐或一批耗尽被误判为空，保持未决。
	PullHold PullStep = "HOLD"
	// PullClose 表示授权失败、依据不可确认或持锁等待远端，关闭派发。
	PullClose PullStep = "CLOSE"
	// PullSeal 表示超大批次拒整轮或跨独立容量池扣位，立即封闭。
	PullSeal PullStep = "SEAL"
)

// PullFacts 是分批领取须分别确认的权威事实，不含凭据或候选正文。
// 候选规模、游标、容量池与授权复核分列，不相互替代或补造。
type PullFacts struct {
	ReadyIndexUsed              bool  // 按就绪索引分批找候选。
	StableCursor                bool  // 使用稳定游标，重启后仍可续读。
	Candidates                  int64 // 本轮候选数量，不作为拒轮依据。
	LargeRoundRejected          bool  // 超过单批上限时拒绝整轮领取。
	BatchExhaustedDeclaredEmpty bool  // 一批耗尽即宣称队列为空。
	WorkerSkipped               bool  // 跳过不适配当前 Worker 的候选。
	IndependentPoolsParallel    bool  // 独立容量池并行领取。
	SamePoolCoordination        bool  // 只在同一容量池协调扣位。
	CrossPoolCoordination       bool  // 是否跨独立容量池协调扣位。
	AuthorizationOutsideLock    bool  // 在线授权结果在队列锁之外取得。
	AuthorizationRechecked      bool  // 提交时复核在线授权结果。
	AuthorizationFailed         bool  // 授权失败。
	AuthorityUnknown            bool  // 授权依据不可确认。
	QueueLockHeldDuringRemote   bool  // 持队列锁等待远端授权调用。
	FairnessPersisted           bool  // 公平状态持久化，重启进度不丢失。
}

// batchPullStep 按「授权边界 → 分批与游标 → 容量池与公平状态」给出结论。
// 授权失败或依据不可确认直接关闭派发，不降级为普通跳过。
// 独立容量池之间并行，扣位协调只在同一容量池内部发生。
func batchPullStep(f PullFacts) PullStep {
	// 超大批次拒整轮或跨独立容量池协调扣位，立即封闭。
	if f.LargeRoundRejected || f.CrossPoolCoordination {
		return PullSeal
	}
	// 授权失败、依据不可确认或持队列锁等待远端调用，关闭派发而非普通跳过。
	if f.AuthorizationFailed || f.AuthorityUnknown || f.QueueLockHeldDuringRemote ||
		!f.AuthorizationOutsideLock || !f.AuthorizationRechecked {
		return PullClose
	}
	// 就绪索引、稳定游标、独立池并行、同池协调与公平持久化缺一不可。
	if !f.ReadyIndexUsed || !f.StableCursor || !f.IndependentPoolsParallel ||
		!f.SamePoolCoordination || !f.FairnessPersisted {
		return PullHold
	}
	// 一批耗尽不宣称队列为空；候选超过单批上限仍继续下一批。
	if f.BatchExhaustedDeclaredEmpty {
		return PullHold
	}
	return PullBatch
}

// candidateBatch 按就绪时间、稳定序号与稳定游标返回至多一批候选。
// 一批耗尽只返回空切片，不宣称队列为空；未知游标保持未决、不重置进度。
// 稳定游标按就绪索引中的稳定标识续读，不依赖本地计时或请求自报位置。
// 返回切片内容只读作本轮候选坐标，不在此处扣位或取得在线授权。
func candidateBatch(entries []QueueEntry, cursor string) []QueueEntry {
	ordered := queueOrder(entries)
	start := 0
	if cursor != "" {
		for start < len(ordered) && ordered[start].ID != cursor {
			start++
		}
		if start == len(ordered) {
			return nil
		}
		start++
	}
	end := start + maxCandidateBatch
	if end > len(ordered) {
		end = len(ordered)
	}
	return ordered[start:end]
}
