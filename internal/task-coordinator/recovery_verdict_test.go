package taskcoordinator

// 本文件用表驱动 t.Run 核对 WAIT／UNKNOWN／SAFE 恢复裁决与取消串行（5.2）。
// 覆盖 WAIT 不证明失败、UNKNOWN 进 RECONCILING 并保留原调用及计量事实、
// 调用方自行解除恢复限制被拒、SAFE 同事务退役／推进／创建且不复用旧资产。
// 断言只证明开发线静态与隔离行为，不作联签、真实联验或生产放行证据。

import (
	"strings"
	"testing"
)

// recoveryFixture 构造 SAFE 事实齐备的恢复准入登记。
func recoveryFixture() RecoveryFacts {
	return RecoveryFacts{
		Verdict: VerdictSafe, EvidenceConfirmed: true, IsolationConfirmed: true,
		TaskStateRechecked: true, AuthorizationRechecked: true, CapacityRechecked: true,
		SameTransaction: true, EpochAdvances: true, FreshDelegation: true,
		OriginalKeyKept: true, UsageFactsKept: true,
	}
}

// TestRecoveryVerdict 核对三态裁决与确切证据引用的失败关闭口径。
func TestRecoveryVerdict(t *testing.T) {
	cases := []struct {
		name    string
		state   string
		ref     string
		want    RecoveryVerdict
		wantErr bool
	}{
		{"WAIT 不带引用", "WAIT", "", VerdictWait, false},
		{"WAIT 携带伪造停止证据", "WAIT", "evidence-1", "", true},
		{"UNKNOWN 带确切引用", "UNKNOWN", "evidence-1", VerdictUnknown, false},
		{"UNKNOWN 缺引用", "UNKNOWN", "", "", true},
		{"UNKNOWN 畸形引用", "UNKNOWN", "bad ref", "", true},
		{"SAFE 带确切引用", "SAFE", "evidence-1", VerdictSafe, false},
		{"SAFE 缺引用", "SAFE", "", "", true},
		{"未知裁决状态", "TIMEOUT", "evidence-1", "", true},
		{"零值裁决", "", "", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := recoveryVerdict(RecoveryEvidence{State: tc.state, Reference: tc.ref})
			if (err != nil) != tc.wantErr {
				t.Fatalf("恢复裁决判定不符：%v", err)
			}
			if got != tc.want {
				t.Fatalf("恢复裁决不符：%s != %s", got, tc.want)
			}
		})
	}
}

// TestRecoveryAdmission 核对 SAFE 准入、UNKNOWN 待核对与各类拒绝口径。
func TestRecoveryAdmission(t *testing.T) {
	base := recoveryFixture()
	cases := []struct {
		name   string
		change func(*RecoveryFacts)
		want   RecoveryAdmission
	}{
		{"SAFE 事实齐备", func(*RecoveryFacts) {}, AdmissionSafe},
		{"UNKNOWN 进待核对", func(f *RecoveryFacts) { f.Verdict = VerdictUnknown }, AdmissionReconcile},
		{"UNKNOWN 与取消争抢仍待核对", func(f *RecoveryFacts) {
			f.Verdict, f.CancelIntent = VerdictUnknown, true
		}, AdmissionReconcile},
		{"WAIT 不证明停止", func(f *RecoveryFacts) { f.Verdict = VerdictWait }, AdmissionHold},
		{"取消意图优先", func(f *RecoveryFacts) { f.CancelIntent = true }, AdmissionHold},
		{"调用方自行解除限制", func(f *RecoveryFacts) { f.EvidenceConfirmed = false }, AdmissionHold},
		{"缺权威隔离", func(f *RecoveryFacts) { f.IsolationConfirmed = false }, AdmissionHold},
		{"任务状态未复核", func(f *RecoveryFacts) { f.TaskStateRechecked = false }, AdmissionHold},
		{"授权未复核", func(f *RecoveryFacts) { f.AuthorizationRechecked = false }, AdmissionHold},
		{"容量未复核", func(f *RecoveryFacts) { f.CapacityRechecked = false }, AdmissionHold},
		{"非同一事务", func(f *RecoveryFacts) { f.SameTransaction = false }, AdmissionHold},
		{"epoch 未推进", func(f *RecoveryFacts) { f.EpochAdvances = false }, AdmissionHold},
		{"复用旧委托或沙箱", func(f *RecoveryFacts) { f.FreshDelegation = false }, AdmissionHold},
		{"换键补发或清空 journal", func(f *RecoveryFacts) { f.OriginalKeyKept = false }, AdmissionHold},
		{"按零用量释放预算", func(f *RecoveryFacts) { f.UsageFactsKept = false }, AdmissionHold},
		{"零值事实不误放行", func(f *RecoveryFacts) { *f = RecoveryFacts{} }, AdmissionHold},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := base
			tc.change(&f)
			if got := recoveryAdmission(f); got != tc.want {
				t.Fatalf("恢复准入不符：%s != %s", got, tc.want)
			}
		})
	}
}

// TestRecoveryRedLines 核对现有恢复事务与取消串行的装配口径。
func TestRecoveryRedLines(t *testing.T) {
	take := functionBody(t, "worker.go", "func (s *WorkerService) take(")
	begin := functionBody(t, "results.go", "func (s *Service) stateBegin(")
	cases := []struct {
		name   string
		source string
		mark   string
	}{
		{"集中裁决接入生产事务", take, "recoveryVerdict(decision)"},
		{"WAIT 分支", take, "case VerdictWait:"},
		{"UNKNOWN 进 RECONCILING", take, `case VerdictUnknown:`},
		{"UNKNOWN 保留恢复证据", take, "INSERT INTO task_runtime.worker_recovery_holds"},
		{"SAFE 分支", take, "case VerdictSafe:"},
		{"SAFE 递增 epoch", take, "epoch = old.Epoch + 1"},
		{"同事务退役旧领取", take, "UPDATE task_runtime.claims SET retired_at"},
		{"同事务创建新领取", take, "INSERT INTO task_runtime.claims"},
		{"新委托独立取得", take, "BootstrapWorker"},
		{"容量与授权复核", take, "s.permit(ctx, w, p, v"},
		{"取消命令先于根任务串行", begin, "claimLock(ctx, t, p, action, key)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(tc.source, tc.mark) {
				t.Fatalf("恢复事务红线缺失：%s", tc.mark)
			}
		})
	}
	if !strings.Contains(take, "RECONCILING") ||
		strings.Contains(take, "DELETE FROM task_runtime.worker_recovery_holds") {
		t.Fatal("UNKNOWN 须保留待核对事实，不得清空恢复 journal")
	}
}
