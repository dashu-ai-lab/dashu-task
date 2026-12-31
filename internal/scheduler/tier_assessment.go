package scheduler

// 本文件集中受理前轻重档评估与执行后校正的判定坐标。
// 固定步骤按最坏允许路径计算，开放式 Harness 按可强制执行约束评估。
// 只有满足轻档硬门槛且有足够同类证据或可验证硬边界才进轻档。
// 历史均值不替代 P50/P95/P99 尾部与硬上限，版本变化不盲用旧样本。
// 无法证明任何安全执行边界时不派发，校正只影响后续同类任务。
// 轻档超限不静默延长、不自动重跑、不反改在途任务分档。
// 校正只改变后续同类任务的预估与容量配置，不改变本轮受理结论。
// 定档与校正各自独立，不以实测样本的形状或字段推断另一条路径。
// 本文件只作开发线判定登记，不作责任域联签、真实联验或生产放行证据。

// TierDecision 是受理前定档或执行后校正的结论，不派发、不延长在途任务。
type TierDecision string

const (
	// DecideLight 表示满足轻档硬门槛且有足够同类证据或可验证硬边界。
	DecideLight TierDecision = "LIGHT"
	// DecideHeavy 表示样本不足、尾部超限或证据不匹配，按重档受理。
	DecideHeavy TierDecision = "HEAVY"
	// DecideNoDispatch 表示无法证明安全执行边界或在途分档被反改，一律不派发。
	DecideNoDispatch TierDecision = "NO_DISPATCH"
	// DecideCorrection 表示校正规则有版本且只用于后续同类任务。
	DecideCorrection TierDecision = "CORRECTION"
)

// TierFacts 是定档与校正须分别确认的权威事实，不含模型或模板正文。
type TierFacts struct {
	TemplateConstraint     bool // 模板约束与本次输入范围已核对。
	InputScopeBound        bool // 本次输入范围已界定，不沿用旧样本范围。
	WorstAllowedPath       bool // 固定步骤按最坏允许路径计算占用窗口。
	HarnessEnforceable     bool // 开放式 Harness 有可强制执行约束。
	LightHardLimit         bool // 轻档硬门槛已满足。
	SameKindEvidence       bool // 有足够同类执行证据。
	VerifiableHardBoundary bool // 有可验证硬边界。
	TailExceeds            bool // P50/P95/P99 任一尾部超硬上限。
	MeanOnlyEvidence       bool // 只凭历史均值较短进轻档。
	VersionChanged         bool // 模型、工具或模板版本已变化。
	SamplesInsufficient    bool // 样本不足或与该模板不匹配。
	SafetyBoundaryUnknown  bool // 无法证明任何安全执行边界。
	ExtendInFlight         bool // 轻档超限静默延长在途任务。
	AutoRerun              bool // 轻档超限自动重跑。
	RestageInFlight        bool // 反改在途任务分档。
	CorrectionOnlyFuture   bool // 执行后校正只用于后续同类任务。
	CorrectionAuditVersion bool // 校正规则可审计且带版本。
}

// tierAssessment 按「安全边界 → 硬门槛 → 同类证据／硬边界」给出受理前定档。
func tierAssessment(f TierFacts) TierDecision {
	// 在途任务不静默延长、不自动重跑、不反改分档；越界即不派发。
	if f.ExtendInFlight || f.AutoRerun || f.RestageInFlight || f.SafetyBoundaryUnknown {
		return DecideNoDispatch
	}
	// 模板约束、输入范围与最坏路径／Harness 硬约束缺一不可证明安全边界。
	if !f.TemplateConstraint || !f.InputScopeBound ||
		(!f.WorstAllowedPath && !f.HarnessEnforceable) {
		return DecideNoDispatch
	}
	// 尾部超限、只凭均值、版本变化或样本不足不匹配一律按重档。
	if f.TailExceeds || f.MeanOnlyEvidence || f.VersionChanged ||
		f.SamplesInsufficient || !f.LightHardLimit {
		return DecideHeavy
	}
	// 足够同类证据或可验证硬边界满足后进轻档，历史分位数不替代硬上限。
	if f.SameKindEvidence || f.VerifiableHardBoundary {
		return DecideLight
	}
	return DecideHeavy
}

// tierCorrection 核对执行后校正的适用范围与规则版本，不触及在途任务。
func tierCorrection(f TierFacts) TierDecision {
	// 规则无版本、影响在途任务或触发延长／重跑，一律不派发也不校正。
	if !f.CorrectionOnlyFuture || !f.CorrectionAuditVersion ||
		f.ExtendInFlight || f.AutoRerun || f.RestageInFlight {
		return DecideNoDispatch
	}
	return DecideCorrection
}
