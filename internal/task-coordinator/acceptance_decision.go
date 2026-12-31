package taskcoordinator

// 本文件集中成果接纳决定的事实判定，不承载接纳事务、成果域读回或计量账本写入。
// acceptance_id 由服务端生成并与原结果命令幂等绑定，不接受调用方自填。
// 无任务写锁时须取得成果域精确版本保护回执，再于本库短事务核对现纪元、取消、
// 决定状态与有效期，原子保存终态与 ACCEPTED；不能接纳则按权威事实关闭。
// 网关 CLOSED 集合、计量快照、确切 proof_ref 缺一或错绑不接纳成功，空集合也须核对。
// 未知保留待核对，重放不改写已完成终态，不复制计量账本。
// A14_FREEZE／A14_ACTION_1 仍 GATE_PENDING，本文件不注册路由、不冻结契约。
// 本文件只作开发线判定登记，不作联签、真实联验或生产放行证据。

const (
	acceptanceIDPrefix = "acceptance_" // 服务端生成的接纳标识前缀，与权威分册示例口径一致。
	acceptanceIDHexLen = 24            // 摘要截取长度，保证标识稳定、不含冒号且可作幂等键。
)

// AcceptanceOutcome 是成果接纳结论，只表达判定，不执行接纳或关门动作。
type AcceptanceOutcome string

const (
	// OutcomeAccepted 表示权威事实齐备后的接纳结论，写入须由本库短事务完成。
	OutcomeAccepted AcceptanceOutcome = "ACCEPTED"
	// OutcomeClosed 是按权威事实关闭，不开放该尝试的成功成果。
	OutcomeClosed AcceptanceOutcome = "CLOSED_WITHOUT_ACCEPTANCE"
	// OutcomeHold 表示未知或已完成终态，保留待核对、不重复关门。
	OutcomeHold AcceptanceOutcome = "HOLD"
)

// AcceptanceFacts 是接纳前须分别核对的权威事实登记，不携带令牌或敏感原文。
type AcceptanceFacts struct {
	CommandKey          string // 原结果命令键，接纳标识须与它幂等绑定。
	CommandDigest       string // 原结果命令规范化摘要，与接纳标识共同防错绑。
	AcceptanceID        string // 服务端生成的接纳标识，不自填、不按报文推算。
	ExactVersionReceipt bool   // 无任务写锁时已取得成果域精确版本保护回执。
	CurrentEpoch        bool   // 现纪元与领取围栏已核对。
	CancelClear         bool   // 无取消请求、无取消终态。
	DecisionFresh       bool   // 决定状态与有效期已核对且未过期。
	ClosedSetChecked    bool   // 网关 CLOSED 集合已逐项核对，空集合也算核对。
	GatewayClosed       bool   // 网关 CLOSED 集合确认成立。
	MeteringSnapshot    bool   // 计量快照已确认，不复制账本。
	ProofBound          bool   // 确切 proof_ref 已绑定且未错绑。
	AlreadyTerminal     bool   // 本域已完成终态，重放不改写。
	EvidenceUnknown     bool   // 权威事实未知，保留待核对。
	LedgerCopied        bool   // 是否复制计量账本，真值一律不接纳。
}

// acceptanceID 由服务端按原结果命令键与规范化摘要生成，拒绝畸形坐标。
// 形态取权威分册的 AcceptanceId 口径，且可直接作为成果域「幂等键等于原 ID」使用。
func acceptanceID(key, requestDigest string) (string, error) {
	// 标识不含请求自报字段，只绑定已持久的原键与原报文摘要。
	if !keyPattern.MatchString(key) || !digestPattern.MatchString(requestDigest) {
		return "", Invalid
	}
	// sha256 形态含冒号，不符合幂等键字符集；只取摘要十六进制段生成稳定标识。
	sum := digest([]string{"acceptance", key, requestDigest})
	return acceptanceIDPrefix + sum[len("sha256:"):][:acceptanceIDHexLen], nil
}

// acceptanceOutcome 按「未知／已完成 → 待核对；事实不全 → 按权威关闭；齐备 → ACCEPTED」。
// 重放不改写已完成终态、不重复关门，不因报告或员工读权代替证据。
func acceptanceOutcome(f AcceptanceFacts) AcceptanceOutcome {
	// 未知、已完成终态或复制账本一律不产生新的接纳决定。
	if f.EvidenceUnknown || f.AlreadyTerminal || f.LedgerCopied {
		return OutcomeHold
	}
	generated, err := acceptanceID(f.CommandKey, f.CommandDigest)
	if err != nil || f.AcceptanceID != generated {
		return OutcomeClosed
	}
	// 短事务核对项与三类证据须分别成立，任一缺失不写成成功终态。
	if f.ExactVersionReceipt && f.CurrentEpoch && f.CancelClear && f.DecisionFresh &&
		f.ClosedSetChecked && f.GatewayClosed && f.MeteringSnapshot && f.ProofBound {
		return OutcomeAccepted
	}
	return OutcomeClosed
}
