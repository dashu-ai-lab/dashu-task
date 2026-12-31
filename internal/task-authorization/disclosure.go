package taskauthorization

// 本文件集中安全拒绝类别、判定不缓存复用与脱敏边界。
// Reason 只表达 Eligible／Ineligible／MaterialUnavailable／UnknownEvidence 等类别。
// MaterialUnavailable 不区分对象不存在、撤权与当前主体未获权限。
// 重新提交、领取与成果回读均须按当次事实重新判定，不复用上次决定。
// 日志、追踪与响应不落令牌、密钥、敏感原文或上游错误详情。
// 拒绝不披露被拒材料 ID、版本、原文或源系统 ACL，只给既有业务提示。
// 判定不携带会话、令牌、密钥或上游错误详情，也不作为可缓存凭证。
// 技术 Trace 与业务审计分离，可观测性字段不得回写判定正文。
// 本文件只作开发线判定登记，不作责任域联签、真实联验或生产放行证据。

// safeReason 只接受已登记的安全拒绝类别，不自行编号或披露对象存在性。
func safeReason(r Reason) bool {
	return r == UnknownEvidence || r == Eligible || r == Ineligible || r == MaterialUnavailable
}

// MaterialRejectionFacts 是材料不可读的三类同等事实，不含材料标识或正文。
type MaterialRejectionFacts struct {
	ObjectMissing       bool // 对象不存在，不单独作为拒绝类别。
	AccessRevoked       bool // 已被撤权，不单独作为拒绝类别。
	SubjectUnauthorized bool // 当前主体无权，不单独作为拒绝类别。
	EvidenceUnknown     bool // 事实不可核验，保持未确定。
}

// materialRejection 对三类事实统一返回 MaterialUnavailable，不披露存在性。
// 事实不可核验与明确不可用分属不同内部三态，不互相降级或补造。
func materialRejection(f MaterialRejectionFacts) Decision {
	if f.EvidenceUnknown {
		return Decision{Undetermined, UnknownEvidence}
	}
	if f.ObjectMissing || f.AccessRevoked || f.SubjectUnauthorized {
		return Decision{Deny, MaterialUnavailable}
	}
	return Decision{Allow, Eligible}
}

// DisclosureFacts 是响应与可观测性边界须分别确认的事实，不含正文或凭据。
type DisclosureFacts struct {
	Rejudged                bool // 本次已按当次事实重新判定。
	DecisionCached          bool // 是否复用缓存的判定。
	TokenLogged             bool // 日志或追踪是否落令牌。
	SecretLogged            bool // 日志或响应是否落密钥。
	SensitiveTextLogged     bool // 是否落被拒材料原文或用户敏感原文。
	UpstreamDetailLogged    bool // 是否返回上游错误详情。
	ObjectExistenceRevealed bool // 响应是否披露对象存在性。
}

// disclosureDecision 核对重新判定与脱敏边界，任一越界按安全类别收口。
func disclosureDecision(f DisclosureFacts) Decision {
	if f.DecisionCached || !f.Rejudged {
		return Decision{Undetermined, UnknownEvidence}
	}
	if f.TokenLogged || f.SecretLogged || f.SensitiveTextLogged ||
		f.UpstreamDetailLogged || f.ObjectExistenceRevealed {
		return Decision{Deny, Ineligible}
	}
	return Decision{Allow, Eligible}
}
