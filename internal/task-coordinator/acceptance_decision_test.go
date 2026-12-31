package taskcoordinator

// 本文件用表驱动 t.Run 核对成果接纳决定与闭合证据（4.6）。
// 覆盖服务端生成 acceptance_id 与原键幂等绑定、网关 CLOSED 集合／计量快照／
// 确切 proof_ref 未确认或错绑不接纳成功、空集合也核对、重放不改写已完成终态。
// 断言只证明开发线静态与隔离行为，不作联签、真实联验或生产放行证据。

import (
	"strings"
	"testing"
)

// decisionFixture 构造事实齐备的接纳核对登记，标识由服务端生成。
func decisionFixture(t *testing.T) AcceptanceFacts {
	t.Helper()
	key, requestDigest := "result-command-0001", "sha256:"+strings.Repeat("a", 64)
	id, err := acceptanceID(key, requestDigest)
	if err != nil {
		t.Fatalf("服务端接纳标识生成失败：%v", err)
	}
	return AcceptanceFacts{
		CommandKey: key, CommandDigest: requestDigest, AcceptanceID: id,
		ExactVersionReceipt: true, CurrentEpoch: true, CancelClear: true, DecisionFresh: true,
		ClosedSetChecked: true, GatewayClosed: true, MeteringSnapshot: true, ProofBound: true,
	}
}

// TestAcceptanceIDGeneration 核对接纳标识只由服务端按原键与原摘要生成。
func TestAcceptanceIDGeneration(t *testing.T) {
	key, requestDigest := "result-command-0001", "sha256:"+strings.Repeat("a", 64)
	cases := []struct {
		name    string
		key     string
		digest  string
		wantErr bool
	}{
		{"合法原键与摘要", key, requestDigest, false},
		{"换原键", "result-command-0002", requestDigest, false},
		{"换原摘要", key, "sha256:" + strings.Repeat("b", 64), false},
		{"畸形原键", "short", requestDigest, true},
		{"畸形摘要", key, "sha256:other", true},
	}
	want, err := acceptanceID(key, requestDigest)
	if err != nil || !keyPattern.MatchString(want) || !id(want) ||
		!strings.HasPrefix(want, acceptanceIDPrefix) {
		t.Fatalf("服务端接纳标识须符合 AcceptanceId 与幂等键口径：%s / %v", want, err)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := acceptanceID(tc.key, tc.digest)
			if (err != nil) != tc.wantErr {
				t.Fatalf("接纳标识判定不符：%v", err)
			}
			if err != nil {
				return
			}
			if !keyPattern.MatchString(got) || strings.Contains(got, ":") ||
				got != acceptanceIDOrEmpty(t, tc.key, tc.digest) {
				t.Fatal("接纳标识须稳定、可作幂等键且不可由调用方自填")
			}
			if (got == want) != (tc.key == key && tc.digest == requestDigest) {
				t.Fatal("接纳标识须绑定原键与原报文摘要")
			}
		})
	}
}

// acceptanceIDOrEmpty 复算同一服务端标识，用于核对稳定性。
func acceptanceIDOrEmpty(t *testing.T, key, requestDigest string) string {
	t.Helper()
	got, err := acceptanceID(key, requestDigest)
	if err != nil {
		t.Fatalf("复算接纳标识失败：%v", err)
	}
	return got
}

// TestAcceptanceOutcome 核对接纳、按权威关闭与保留待核对的边界。
func TestAcceptanceOutcome(t *testing.T) {
	base := decisionFixture(t)
	cases := []struct {
		name   string
		change func(*AcceptanceFacts)
		want   AcceptanceOutcome
	}{
		{"事实齐备接纳成功", func(*AcceptanceFacts) {}, OutcomeAccepted},
		{"网关集合未核对", func(f *AcceptanceFacts) { f.ClosedSetChecked = false }, OutcomeClosed},
		{"网关集合未确认", func(f *AcceptanceFacts) { f.GatewayClosed = false }, OutcomeClosed},
		{"计量快照未确认", func(f *AcceptanceFacts) { f.MeteringSnapshot = false }, OutcomeClosed},
		{"确切成果引用错绑", func(f *AcceptanceFacts) { f.ProofBound = false }, OutcomeClosed},
		{"错绑接纳标识", func(f *AcceptanceFacts) { f.AcceptanceID = "client-supplied" }, OutcomeClosed},
		{"命令键错绑", func(f *AcceptanceFacts) { f.CommandKey = "other-command-0001" }, OutcomeClosed},
		{"缺精确版本保护回执", func(f *AcceptanceFacts) { f.ExactVersionReceipt = false }, OutcomeClosed},
		{"现纪元未核对", func(f *AcceptanceFacts) { f.CurrentEpoch = false }, OutcomeClosed},
		{"取消请求或终态", func(f *AcceptanceFacts) { f.CancelClear = false }, OutcomeClosed},
		{"决定状态或有效期过期", func(f *AcceptanceFacts) { f.DecisionFresh = false }, OutcomeClosed},
		{"权威事实未知", func(f *AcceptanceFacts) { f.EvidenceUnknown = true }, OutcomeHold},
		{"重放已完成终态", func(f *AcceptanceFacts) { f.AlreadyTerminal = true }, OutcomeHold},
		{"复制计量账本", func(f *AcceptanceFacts) { f.LedgerCopied = true }, OutcomeHold},
		{"零值事实不默认接纳", func(f *AcceptanceFacts) { *f = AcceptanceFacts{} }, OutcomeClosed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := base
			tc.change(&f)
			if got := acceptanceOutcome(f); got != tc.want {
				t.Fatalf("接纳决定不符：%s != %s", got, tc.want)
			}
		})
	}
}

// TestAcceptanceRedLines 核对现有结果上报与接纳分离的装配口径。
func TestAcceptanceRedLines(t *testing.T) {
	complete := functionBody(t, "results.go", "func (s *Service) Complete(")
	replay := functionBody(t, "results.go", "func (s *Service) stateReplay(")
	bounds := idempotencySource(t, "claim_recovery_bounds.go")
	routes := functionBody(t, "http.go", "func (s *Service) mountTaskRoutes(")
	cases := []struct {
		name   string
		source string
		mark   string
		ban    bool
	}{
		{"报告只是报告", complete, "s.results.VerifyResult", false},
		{"确切成果引用缺失拒绝", complete, "!id(proof.Reference)", false},
		{"结果错绑拒绝", complete, "proof.Outcome != result.Outcome", false},
		{"材料错绑拒绝", complete, "digest(proof.Artifacts) != digest(result.Artifacts)", false},
		{"成果权威现时验权", complete, "AuthorizeArtifacts", false},
		{"现纪元与租约围栏", complete, "s.currentForWrite", false},
		{"结果报告持久登记", complete, "INSERT INTO task_runtime.results", false},
		{"接纳后退役领取", complete, "retired_at IS NULL", false},
		{"重放同键异参冲突", bounds, "return KeyConflict", false},
		{"重放集中原键读回判定", replay, "storedResultReadback(StoredReceiptFacts{", false},
		{"重放沿用原快照", replay, "snap.ID == task && snap.Attempt == attempt", false},
		{"成果决定候选不注册", routes, "artifact-acceptance-decisions", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if strings.Contains(tc.source, tc.mark) == tc.ban {
				t.Fatalf("接纳红线不符：%s / 禁止=%v", tc.mark, tc.ban)
			}
		})
	}
	if len(CandidateRoutes()) != 0 || CandidateEnabled(CandidateA14Freeze, true) {
		t.Fatal("A14 契约冻结候选须保持默认关闭")
	}
}
