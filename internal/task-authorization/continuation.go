package taskauthorization

// 本文件集中执行期持续校验、续租凭据边界与同宿主／跨宿主调用边界。
// 持久领取后持续校验当前身份、泳道、领取与纪元，撤权后新准入立即拒绝。
// 续租只按 CONTINUE／CANCEL 处理租约，不续签凭据、不扩大受众。
// 授权模块只返回当次判定，不签令牌、不新增业务表、不调用自身 HTTP。
// 同宿主走应用端口直连，跨宿主走私有 HTTP／可靠消息，不跳过原幂等或条件写。
// 技术 Trace 与业务审计分离，判定不携带凭据、上游错误详情或敏感原文。
// 同宿主应用端口与外部 API 执行同一业务验证，不因直连放宽准入。
// 判定结论只对该次现时事实有效，执行期各阶段仍须独立重新核验。
// 本文件只作开发线判定登记，不作责任域联签、真实联验或生产放行证据。

// ContinuationFacts 是执行期持续校验须分别确认的事实，不含令牌或正文。
type ContinuationFacts struct {
	CurrentIdentity            bool // 当前身份已现时验真。
	CurrentLane                bool // 当前泳道与领取绑定一致。
	CurrentClaim               bool // 当前领取与纪元围栏一致。
	CurrentEpoch               bool // 现纪元已核对，非旧纪元迟到请求。
	RenewRefreshesCredential   bool // 续租是否顺带刷新执行委托。
	RenewWidensAudience        bool // 续租是否扩大受众。
	TokenIssuedByAuthorization bool // 授权模块被要求签令牌或凭据。
	NewBusinessTable           bool // 授权模块新增业务表。
	SameHostDirectPort         bool // 同宿主经调用方定义的应用端口直连。
	SelfHTTPCall               bool // 模块调用自身 HTTP 完成受理。
	CrossHostPrivateTransport  bool // 跨宿主走私有 HTTP／可靠消息。
	CrossModuleRepository      bool // 跨模块访问仓储或共享写权限。
	OriginalIdempotencyKept    bool // 保留原幂等键域。
	ConditionalWriteKept       bool // 保留撤销时的现时复核与条件写。
	RevocationSinceLastCheck   bool // 上次判定后已发生撤权。
}

// executionContinuation 按「凭据边界 → 持续校验 → 调用与写入边界」给出判定。
// 任一事实未齐保持未确定，越界行为按安全拒绝类别收口。
func executionContinuation(f ContinuationFacts) Decision {
	// 授权模块签令牌、新增业务表、调用自身 HTTP 或跨模块仓储一律拒绝。
	if f.TokenIssuedByAuthorization || f.NewBusinessTable || f.SelfHTTPCall || f.CrossModuleRepository {
		return Decision{Deny, Ineligible}
	}
	// 续租只处理租约，凭据与受众不续签、不扩大。
	if f.RenewRefreshesCredential || f.RenewWidensAudience {
		return Decision{Deny, Ineligible}
	}
	// 撤权后新准入立即拒绝，不沿用上一次的正向判定。
	if f.RevocationSinceLastCheck {
		return Decision{Deny, Ineligible}
	}
	// 当前身份、泳道、领取、纪元及同宿主／跨宿主端口边界缺一不可。
	if !f.CurrentIdentity || !f.CurrentLane || !f.CurrentClaim || !f.CurrentEpoch ||
		!f.SameHostDirectPort || !f.CrossHostPrivateTransport {
		return Decision{Undetermined, UnknownEvidence}
	}
	// 组内直连仍执行同一业务验证，不跳过原幂等键域或条件写。
	if !f.OriginalIdempotencyKept || !f.ConditionalWriteKept {
		return Decision{Undetermined, UnknownEvidence}
	}
	return Decision{Allow, Eligible}
}
