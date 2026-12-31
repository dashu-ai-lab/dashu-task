package taskcoordinator

// 本文件集中保守租约窗口、执行绑定受众与结果报告／接纳分离的判定。
// 可信领取或续租回执以 expires_at−90s 为保守基准，下一次续租最迟在基准后 10 秒发起。
// 回执超上界或不能在旧保护期内完成门禁更新立即封闭，不续活出站、不重计、不补发追赶。
// 执行绑定与锁定配置按独立受众读取；CONFIRM 与 EXECUTE 分离，不以最新配置或最新登记改绑。
// 上报只是报告，独立接纳动作须核对执行终止、真实调用、计量、现纪元与确切成果版本。
// 回执未知、重启或冲突按原领取查证，不换键重建、不据本地状态复位。
// 已持久处理结果只按现时查证权、原坐标、原键与原报文读回原处理事实。
// 同键异参按已登记 409002 收口，旧租约失效不恢复写权、不补报。
// 本文件只作开发线判定登记，不作联签、真实联验或生产放行证据。

import "time"

const (
	leaseBasisLeadSeconds = 90          // expires_at−90s 的保守基准提前量（秒）。
	renewGraceSeconds     = 10          // 保守基准后最迟发起下一次续租（秒）。
	sixDigitCodeMin       = 100000      // 六位异步错误码下界。
	sixDigitCodeMax       = 999999      // 六位异步错误码上界。
	outcomeSucceeded      = "SUCCEEDED" // 成功报告，须附非空确切成果引用。
	outcomeFailed         = "FAILED"    // 失败报告，且仅此状态传六位失败码。
	outcomeCancelled      = "CANCELLED" // 取消终态报告，不得携带六位失败码。
)

// LeaseStep 是迟到回执的收口结论，只表达坐标，不发起续租或出站。
type LeaseStep string

const (
	// LeaseRenew 表示仍在保守窗口内且旧保护期可完成门禁更新。
	LeaseRenew LeaseStep = "RENEW"
	// LeaseSeal 表示超上界或旧保护期失效，立即按原围栏封闭。
	LeaseSeal LeaseStep = "SEAL"
	// LeaseUndecided 表示窗口坐标缺失，保持未决、不补造时刻。
	LeaseUndecided LeaseStep = "UNDECIDED"
)

// StoredReceiptFacts 是已持久处理结果读回前的现时事实登记，不含报告正文或凭据。
// 读回只查原处理事实：现时查证权、原命令键、原报文摘要与原坐标缺一不可。
// 旧租约失效只封闭写权，不因读回而恢复领取或重新上报。
type StoredReceiptFacts struct {
	ReadAuthority       bool // 现时 task.read 查证权已通过。
	ActionAuthority     bool // 现时原动作授权已通过。
	OriginalKey         bool // 按原命令键查证，不换键重建。
	SameKeyDigest       bool // 原键下报文摘要一致，同键异参另行冲突。
	ReceiptDecoded      bool // 原回执可解码，不补造快照。
	OriginalCoordinates bool // 原回执 task_id／attempt_id 与原坐标一致。
	WriteRevival        bool // 是否要求旧租约失效后恢复写权。
}

// ExecutionBindingFacts 是执行绑定与锁定配置读回的现时事实登记，不含配置正文或凭据。
// 受众与阶段取自已验真凭据，不按报文字段形状切档或补造坐标。
// 锁版读回只认首次派发前锁定的发布代次、现时阻断与原 accept_before。
type ExecutionBindingFacts struct {
	Audience         string // 独立宿主受众，只取已验真凭据受众。
	Phase            string // 读取阶段 CONFIRM／EXECUTE，不按字段形状切档。
	DeviceProof      bool   // EXECUTE 须有实际设备的证明。
	ExecuteRead      bool   // 是否请求 EXECUTE 坐标或锁定配置正文。
	LockedVersion    bool   // 首次派发前锁定的发布代次已读回。
	AcceptBefore     bool   // 原 accept_before 与现时阻断已核对。
	ShapePickedPilot bool   // 是否按字段形状选择 PILOT。
}

// ResultReportFacts 是独立接纳动作须分别核对的权威事实登记，不含报告正文。
type ResultReportFacts struct {
	Outcome             string // 报告结果，只作报告不接纳为证据。
	NonEmptyProof       bool   // 首次成功须附非空确切 proof_ref。
	SixDigitFailure     bool   // 仅 FAILED 传六位 failure_code。
	ExecutionTerminated bool   // 执行终止已由权威证据确认。
	RealInvocation      bool   // 真实调用与计量调用链已确认。
	MeteringConfirmed   bool   // 计量事实已确认，不复用报告计数。
	CurrentEpoch        bool   // 现纪元与领取围栏匹配。
	ExactArtifact       bool   // 确切成果版本已确认。
	ReportOnly          bool   // 入口只接收报告，不直接写接纳决定。
	AuthorityRead       bool   // 是否借员工列表／读路径代替接纳。
	LeaseValid          bool   // 租约有效，失效不恢复写权。
	SameKeyDigest       bool   // 原键与原报文摘要一致，同键异参另行冲突。
}

// renewalWindow 返回保守基准与基准后最迟续租时刻，不取自请求自报时钟。
// 基准只由可信领取或续租回执的 expires_at 推导，不按本地计时重算。
// 窗口上界用于收口迟到回执，不构成可无限延长的续租许可。
func renewalWindow(expires time.Time) (time.Time, time.Time) {
	basis := expires.Add(-time.Duration(leaseBasisLeadSeconds) * time.Second)
	return basis, basis.Add(time.Duration(renewGraceSeconds) * time.Second)
}

// leaseReceiptDecision 按保守窗口与旧保护期给出唯一收口结论。
// 迟到成功回执不续活旧执行，超上界立即封闭，不重计或补发追赶事件。
// 只有落在保守基准至上界的窗口且旧保护期可完成门禁更新才允许续租。
// 其余结论一律封闭出站，按原围栏等待权威查证，不启动新的执行。
func leaseReceiptDecision(expires, arrival time.Time, protectionValid bool) LeaseStep {
	if expires.IsZero() || arrival.IsZero() {
		return LeaseUndecided
	}
	basis, latest := renewalWindow(expires)
	if !arrival.Before(basis) && !arrival.After(latest) && protectionValid && arrival.Before(expires) {
		return LeaseRenew
	}
	return LeaseSeal
}

// storedResultReadback 只按现时查证权、原键原报文与原坐标读回原处理事实。
// 未知、重启或冲突按原领取查证，不换键重建、不重计、不补发追赶。
// 现时查证权由调用方在同一事务内取得，判定只接收已确认的权威事实。
// 读回结论只表达可否取原回执，不新建命令、不推进事件序号或成果状态。
func storedResultReadback(f StoredReceiptFacts) error {
	// 缺现时查证权、换键重建或要求恢复写权一律失败关闭。
	if !f.ReadAuthority || !f.ActionAuthority || !f.OriginalKey || f.WriteRevival {
		return PolicyDown
	}
	// 同键异参按已登记 409002 拒绝，不改写原回执、不重新接纳。
	if !f.SameKeyDigest {
		return KeyConflict
	}
	// 原回执不可解码或坐标不符按已登记内部错误收口，不补造事实。
	if !f.ReceiptDecoded || !f.OriginalCoordinates {
		return Internal
	}
	return nil
}

// executionBindingRead 核对受众、阶段、设备证明与首次派发前锁定的原值。
// CONFIRM 越界读 EXECUTE 坐标、补绑定重算 accept_before 与按形状选 PILOT 均拒绝。
// 锁版读回核对发布代次与现时阻断，不以最新配置或最新登记改绑在途 run_key。
func executionBindingRead(f ExecutionBindingFacts) error {
	// 受众与阶段同时核验，未知组合不补造主体、泳道或受众。
	if e := verifyAudiencePhase(f.Audience, f.Phase); e != nil {
		return e
	}
	// 按字段形状选 PILOT 一律拒绝，不因请求形状切档。
	if f.ShapePickedPilot {
		return Invalid
	}
	// CONFIRM 越界读 EXECUTE 坐标或借只读验真凭据读取执行绑定正文。
	if f.Phase == phaseConfirm && f.ExecuteRead {
		return Forbidden
	}
	// EXECUTE 须有实际设备证明，只读验真成功不写成写已接通。
	if f.Phase == phaseExecute && (!f.DeviceProof || !f.ExecuteRead) {
		return Unauthorized
	}
	// 锁版读回与执行验权只认首次派发前锁定的原值与原 accept_before。
	if !f.LockedVersion || !f.AcceptBefore {
		return PolicyDown
	}
	return nil
}

// validFailureCode 只接受已登记六位异步错误码，不自行编号或跨层猜测。
// 范围外编号不是已登记异步错误码，缺失或冲突按失败关闭处理。
func validFailureCode(code int64) bool {
	return code >= sixDigitCodeMin && code <= sixDigitCodeMax
}

// resultReportAdmission 核对报告边界与独立接纳事实，返回已登记带码错误。
// 独立接纳动作与报告入口分离，员工判权只保留在终态后的读路径。
// RECONCILING 不写成成功，失联、失租、无权或意图未知均不补报。
func resultReportAdmission(f ResultReportFacts) error {
	// 入口只接收报告，员工读路径不得用于接纳或补报。
	if !f.ReportOnly || f.AuthorityRead {
		return Unauthorized
	}
	if !f.LeaseValid || !f.SameKeyDigest {
		return KeyConflict
	}
	// 成功报告须非空确切 Ref，不把 RECONCILING 写成成功。
	if f.Outcome == outcomeSucceeded && !f.NonEmptyProof {
		return Conflict
	}
	// 取消终态报告不携带失败码，也不补造成果引用。
	if f.Outcome == outcomeCancelled && f.SixDigitFailure {
		return Conflict
	}
	// 仅 FAILED 传六位失败码，其余报告携带失败码一律拒绝。
	if f.Outcome == outcomeFailed && !f.SixDigitFailure {
		return Invalid
	}
	if f.Outcome != outcomeFailed && f.SixDigitFailure {
		return Conflict
	}
	if f.Outcome != outcomeSucceeded && f.Outcome != outcomeFailed && f.Outcome != outcomeCancelled {
		return Conflict
	}
	// 上报本身不是证据，独立接纳须分别核对五类权威事实。
	if !f.ExecutionTerminated || !f.RealInvocation || !f.MeteringConfirmed ||
		!f.CurrentEpoch || !f.ExactArtifact {
		return PolicyDown
	}
	return nil
}
