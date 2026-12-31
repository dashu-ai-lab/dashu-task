package taskauthorization

// 本文件集中 Admission／Execution／ResultRead 三类判定阶段与可信事实边界。
// 判定零值恒为 Undetermined，不因未初始化或超时意外放行到发布检查或预算估算。
// Allow 只表示继续当前阶段，不代表模型调用、预算或执行委托已获准。
// 五维可信作用域独立隔离，材料 ID／Version／Digest 三字段共同作为回执关联键。
// 重新提交、领取与成果回读均须重新请求当前事实，不复用先前的决定。
// 本文件只作开发线判定登记，不作责任域联签、真实联验或生产放行证据。

// Stage 是三类判定的阶段标识，零值不代表任何已确认阶段。
type Stage uint8

const (
	// StageUndetermined 是零值，未初始化阶段一律失败关闭。
	StageUndetermined Stage = iota
	// StageAdmission 表示提交准入，只判断能否进入当前阶段。
	StageAdmission
	// StageExecution 表示执行期持续校验，须重新请求现时事实。
	StageExecution
	// StageResultRead 表示成果读回判定，不复用提交阶段的决定。
	StageResultRead
)

// StageFacts 是各阶段判定须分别确认的事实，不含会话、令牌或材料正文。
type StageFacts struct {
	Stage               Stage // 本次请求的判定阶段。
	Subject             Scope // 已验真调用上下文转换的主体范围。
	FactScope           Scope // 事实所有者回显的五维范围。
	HasMaterial         bool  // 本次判定是否涉及材料引用。
	Material            Ref   // 材料的确切版本与摘要关联键。
	CurrentFacts        bool  // 事实为本次请求现时读取。
	DecisionReused      bool  // 是否复用上次 Decision。
	SelfReportedSubject bool  // 是否从材料所属账号推导主体。
	RefMissingVersion   bool  // 引用是否只给对象 ID 或旧版本。
	RefWrongDigest      bool  // 相同版本是否带错误摘要。
}

// scopeIsolated 逐维核对租户、环境、员工、设备与泳道，不按员工 ID 跨范围匹配。
func scopeIsolated(subject, fact Scope) bool {
	return subject == fact && subject.valid()
}

// refBound 要求三字段共同定位确切对象版本与内容，不接受只按 ID 的证据。
func refBound(r Ref) bool {
	return r.ID != "" && r.Version != "" && r.Digest != ""
}

// stageDecision 按「作用域 → 材料回执键 → 当前事实 → 阶段」给出唯一判定。
// 任一事实未齐返回 Undetermined／UnknownEvidence，不继续到发布检查或预算估算。
func stageDecision(f StageFacts) Decision {
	// 零值阶段、非现时事实或复用决定先保持未确定，不意外放行。
	if f.Stage == StageUndetermined || !f.CurrentFacts || f.DecisionReused {
		return Decision{}
	}
	// 自报主体或跨维度匹配先按安全拒绝类别收口，不补造作用域字段。
	if f.SelfReportedSubject || !scopeIsolated(f.Subject, f.FactScope) {
		return Decision{Deny, Ineligible}
	}
	// 只给对象 ID、旧版本或错误摘要按 UNKNOWN 证据处理并要求确切 Ref。
	if (f.HasMaterial && !refBound(f.Material)) || f.RefMissingVersion || f.RefWrongDigest {
		return Decision{Undetermined, UnknownEvidence}
	}
	switch f.Stage {
	case StageAdmission, StageExecution, StageResultRead:
		return Decision{Allow, Eligible}
	default:
		return Decision{}
	}
}
