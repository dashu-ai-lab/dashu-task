package taskauthorization

// 本文件集中权威资格事实不可核验时的失败关闭判定。
// 资格证据缺失、互相冲突、上游超时或目录新鲜度不可核验一律保持未确定。
// UnknownEvidence 不等价于没有权限，Modes 为 nil 不得当作「无获准模式」。
// KnownGroups 为假不得继续到发布检查或预算估算，也不沿用旧许可。
// 不以静态角色、空材料、本地路径或演示模式替代真实事实端口装配。
// 判定不缓存复用，也不把旧许可、空材料或登录状态当作权威资格事实。
// 未知与明确拒绝分属不同安全类别，消费方不得据此披露上游错误详情。
// 本文件只作开发线判定登记，不作责任域联签、真实联验或生产放行证据。

// AuthorityFacts 是资格事实链路须分别确认的边界登记，不含令牌或上游详情。
type AuthorityFacts struct {
	EvidenceComplete       bool // 资格事实完整且逐项可核验。
	EvidenceConflicting    bool // 资格所有者事实互相冲突。
	UpstreamTimeout        bool // 资格所有者或目录查询超时。
	FreshnessUnknown       bool // 目录新鲜度不可核验。
	ModesNil               bool // Modes 为 nil，权威未提供模式事实。
	ModesEmptyConfirmed    bool // 已确认没有获准模式，与 nil 语义不同。
	KnownGroups            bool // 已知组成员事实，为假不得继续。
	ConfirmedBlocked       bool // 已确认的业务阻断项，不是超时推断。
	StaticRoleFallback     bool // 是否以静态角色替代权威。
	EmptyMaterialFallback  bool // 是否以空材料绕过权限查询。
	LocalPathFallback      bool // 是否以本地路径替代权威读端口。
	DemoOriginEnabled      bool // 是否启用旧演示模式。
	DemoOriginGuardRemoved bool // 是否删去演示模式校验后直接启用。
	RealFactPortAssembled  bool // 真实事实端口已装配而非演示适配器。
}

// authorityBlocked 只把已确认的业务事实写成阻断，超时不得转换为 true。
func authorityBlocked(f AuthorityFacts) bool {
	return f.ConfirmedBlocked && f.EvidenceComplete && !f.EvidenceConflicting &&
		!f.UpstreamTimeout && !f.FreshnessUnknown && f.KnownGroups
}

// authorityDecision 按「权威装配 → 未知事实 → 明确阻断／无模式」给出唯一判定。
// 未知一律为 Undetermined／UnknownEvidence，不把超时写成 Blocked=true。
func authorityDecision(f AuthorityFacts) Decision {
	// 演示适配器、删去演示校验或替代权威读端口一律拒绝，不生成正向证据。
	if f.DemoOriginEnabled || f.DemoOriginGuardRemoved || f.StaticRoleFallback ||
		f.EmptyMaterialFallback || f.LocalPathFallback || !f.RealFactPortAssembled {
		return Decision{Deny, Ineligible}
	}
	// 缺失、冲突、超时、新鲜度未知、Modes 为 nil 或组事实未知保持未确定。
	if !f.EvidenceComplete || f.EvidenceConflicting || f.UpstreamTimeout ||
		f.FreshnessUnknown || f.ModesNil || !f.KnownGroups {
		return Decision{Undetermined, UnknownEvidence}
	}
	// 明确阻断与已确认的「无获准模式」都属完整事实支持的负面判定。
	if authorityBlocked(f) || f.ModesEmptyConfirmed {
		return Decision{Deny, Ineligible}
	}
	return Decision{Allow, Eligible}
}
