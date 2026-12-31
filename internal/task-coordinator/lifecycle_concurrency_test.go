package taskcoordinator

// 本文件补齐第 4 组的并发表驱动用例，用 go test -race 核对纯判定路径无共享状态。
// 覆盖并发受理坐标、取消三事实、一次续办与接纳决定，以及事务串行与快照推进口径。
// 真实联库并发受理与终态竞争仍受 PostgreSQL 夹具阻塞，不以内存并发冒充通过。
// 断言只证明开发线静态与隔离行为，不作联签、真实联验或生产放行证据。

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// TestConcurrentLifecycleDecisions 核对并发生命周期判定不共享可变状态。
func TestConcurrentLifecycleDecisions(t *testing.T) {
	workers, rounds := 8, 32
	receipt, location := acceptanceFixture()
	approved := decisionFixture(t)
	cases := []struct {
		name string
		run  func() string
		want string
	}{
		{"并发受理回执坐标", func() string {
			got, err := acceptanceReadCoordinate(receipt, location)
			if err != nil {
				return "error"
			}
			return got
		}, pathTasks + "task-1"},
		{"并发取消三事实", func() string {
			status, _ := cancellationOutcome(cancellationFixture())
			return status
		}, statusCancelled},
		{"并发一次续办", func() string {
			return string(continuationOutcome(submissionFixture()))
		}, string(StepOnce)},
		{"并发成果接纳决定", func() string {
			return string(acceptanceOutcome(approved))
		}, string(OutcomeAccepted)},
		{"并发未知查证不推进", func() string {
			return string(unknownVerification(UnknownVerification{}))
		}, string(StepUndecided)},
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
				t.Fatalf("并发判定出现 %d 次越权或串抢结论", wrong.Load())
			}
		})
	}
}

// TestTerminalContentionBoundaries 核对终态竞争的事务与快照口径。
func TestTerminalContentionBoundaries(t *testing.T) {
	begin := functionBody(t, "results.go", "func (s *Service) stateBegin(")
	accept := functionBody(t, "service.go", "func (s *Service) accept(")
	update := functionBody(t, "results.go", "func updateState(")
	fixtures := idempotencySource(t, "../../docs/fixture-blockers.md")
	cases := []struct {
		name   string
		source string
		mark   string
	}{
		{"命令先于根任务串行", begin, "claimLock(ctx, t, p, action, key)"},
		{"受理同键事务锁", accept, "pg_advisory_xact_lock(hashtextextended($1,0))"},
		{"受理原键查证", accept, "c.command_key=$4"},
		{"终态快照原子推进", update, "snapshot_sequence=snapshot_sequence+1"},
		{"终态操作状态同步", update, "UPDATE task_runtime.operations SET status"},
		{"真实并发夹具阻塞登记", fixtures, "TASK_TEST_POSTGRES_DSN"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(tc.source, tc.mark) {
				t.Fatalf("并发与终态竞争口径缺失：%s", tc.mark)
			}
		})
	}
}
