package taskcoordinator

// 本文件补齐第 5 组的并发表驱动用例，用 go test -race 核对纯判定路径无共享状态。
// 覆盖旧纪元、重复回执、迟到回执、恢复事务串抢与结果接纳分离五条判定路径。
// 真实联库领取、恢复事务与迟到回执仍受 PostgreSQL／权威夹具阻塞，不以内存并发冒充通过。
// 断言只证明开发线静态与隔离行为，不作联签、真实联验或生产放行证据。

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestConcurrentClaimRecoveryDecisions 核对并发领取恢复判定不串抢、不越权。
func TestConcurrentClaimRecoveryDecisions(t *testing.T) {
	workers, rounds := 8, 32
	expires := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	basis, latest := renewalWindow(expires)
	safe := recoveryFactsFixture()
	cases := []struct {
		name string
		run  func() string
		want string
	}{
		{"并发旧纪元围栏", func() string { return string(claimLeaseFence(true, true)) }, string(FenceCheck)},
		{"并发旧纪元指令不放行", func() string {
			f := readinessFixture()
			f.CurrentClaim = false
			return string(instructionStep(f))
		}, string(StepHoldInstruction)},
		{"并发同键重复回执读回", func() string {
			if err := storedResultReadback(receiptFixture()); err != nil {
				return "error"
			}
			return "ok"
		}, "ok"},
		{"并发同键异参冲突", func() string {
			f := receiptFixture()
			f.SameKeyDigest = false
			if err := storedResultReadback(f); err != KeyConflict {
				return "error"
			}
			return "ok"
		}, "ok"},
		{"并发保守窗口内续租", func() string {
			return string(leaseReceiptDecision(expires, basis, true))
		}, string(LeaseRenew)},
		{"并发迟到回执封闭", func() string {
			return string(leaseReceiptDecision(expires, latest.Add(time.Nanosecond), true))
		}, string(LeaseSeal)},
		{"并发取消与恢复串抢", func() string {
			f := safe
			f.CancelIntent = true
			return string(recoveryAdmission(f))
		}, string(AdmissionHold)},
		{"并发 SAFE 恢复准入", func() string {
			return string(recoveryAdmission(safe))
		}, string(AdmissionSafe)},
		{"并发执行绑定受众", func() string {
			if err := executionBindingRead(bindingFixture()); err != nil {
				return "error"
			}
			return "ok"
		}, "ok"},
		{"并发五类事实接纳", func() string {
			if err := resultReportAdmission(reportFixture()); err != nil {
				return "error"
			}
			return "ok"
		}, "ok"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var wg sync.WaitGroup
			var wrong atomic.Int64
			for i := 0; i < workers; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for j := 0; j < rounds; j++ {
						if tc.run() != tc.want {
							wrong.Add(1)
						}
					}
				}()
			}
			wg.Wait()
			if wrong.Load() != 0 {
				t.Fatalf("并发领取恢复判定出现 %d 次越权或串抢结论", wrong.Load())
			}
		})
	}
}

// recoveryFactsFixture 构造 SAFE 且各权威事实齐备的恢复准入登记。
func recoveryFactsFixture() RecoveryFacts {
	return RecoveryFacts{
		Verdict: VerdictSafe, EvidenceConfirmed: true, IsolationConfirmed: true,
		TaskStateRechecked: true, AuthorizationRechecked: true, CapacityRechecked: true,
		SameTransaction: true, EpochAdvances: true, FreshDelegation: true,
		OriginalKeyKept: true, UsageFactsKept: true,
	}
}

// TestClaimRecoveryGroupCoverage 核对第 5 组接线、测试文件与事务串行口径齐全。
func TestClaimRecoveryGroupCoverage(t *testing.T) {
	results := idempotencySource(t, "results.go")
	workerResults := idempotencySource(t, "worker_results.go")
	worker := idempotencySource(t, "worker.go")
	workerHTTP := idempotencySource(t, "worker_http.go")
	begin := functionBody(t, "results.go", "func (s *Service) stateBegin(")
	cases := []struct {
		name   string
		source string
		mark   string
	}{
		{"领取序号集中判定", results, "claimEventSequence(previous, event.Sequence, event.Type)"},
		{"Worker 序号集中判定", workerResults, "claimEventSequence(previous, event.Sequence, event.Type)"},
		{"恢复裁决集中判定", worker, "recoveryVerdict(decision)"},
		{"原键读回集中判定", results, "storedResultReadback(StoredReceiptFacts{"},
		{"执行绑定受众集中判定", workerHTTP, "executionBindingRead(ExecutionBindingFacts{"},
		{"本机接纳集中判定", results, "resultReportAdmission(ResultReportFacts{"},
		{"Worker 接纳集中判定", workerResults, "resultReportAdmission(ResultReportFacts{"},
		{"取消命令先于根任务串行", begin, "claimLock(ctx, t, p, action, key)"},
		{"Worker 命令事务锁", worker, "workerLock(ctx, t, w, action, key)"},
		{"领取唯一性表驱动", idempotencySource(t, "claim_readiness_test.go"), "t.Run("},
		{"恢复裁决表驱动", idempotencySource(t, "recovery_verdict_test.go"), "t.Run("},
		{"保守租约表驱动", idempotencySource(t, "claim_recovery_bounds_test.go"), "t.Run("},
		{"执行绑定表驱动", idempotencySource(t, "execution_binding_read_test.go"), "t.Run("},
		{"报告接纳表驱动", idempotencySource(t, "result_report_admission_test.go"), "t.Run("},
		{"真实并发夹具阻塞登记", idempotencySource(t, "../../docs/fixture-blockers.md"), "TASK_TEST_POSTGRES_DSN"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(tc.source, tc.mark) {
				t.Fatalf("第 5 组覆盖口径缺失：%s", tc.mark)
			}
		})
	}
}
