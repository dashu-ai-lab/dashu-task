package scheduler

// 本文件补齐第 6 组的并发表驱动用例，用 go test -race 核对纯判定路径无共享状态。
// 覆盖停用竞态、分层公平、原子占位、锁档与校正、大规模候选与公平状态重启恢复。
// 真实多用户压测、在线授权与容量池联验仍受夹具阻塞，不以内存并发冒充通过。
// 断言只证明开发线静态与隔离行为，不作联签、真实联验或生产放行证据。

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestConcurrentDispatchDecisions 核对并发调度判定不串抢、不越权。
func TestConcurrentDispatchDecisions(t *testing.T) {
	workers, rounds := 8, 32
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	cases := []struct {
		name string
		run  func() string
		want string
	}{
		{"并发停用先提交", func() string {
			f := occurrenceFixture()
			f.StopCommitted = true
			return string(occurrenceAdmission(f))
		}, string(OccurrenceHold)},
		{"并发资格先提交", func() string {
			f := occurrenceFixture()
			f.StopCommitted, f.QualificationFirst = true, true
			return string(occurrenceAdmission(f))
		}, string(OccurrenceInFlight)},
		{"并发未知回执原键查证", func() string {
			f := occurrenceFixture()
			f.ReceiptUnknown = true
			return string(occurrenceAdmission(f))
		}, string(OccurrenceLookup)},
		{"并发分层公平选择", func() string { return string(fairnessChoice(fairnessBase())) }, string(FairnessSelect)},
		{"并发加权运行时间", func() string {
			if weightedRuntime(2, 3*time.Second, LevelProject) != 2*projectWeight*3000 {
				return "error"
			}
			return "ok"
		}, "ok"},
		{"并发原子占位", func() string { return string(slotAdmission(slotFixture())) }, string(SlotOccupy)},
		{"并发跨实例重复申报", func() string {
			f := slotFixture()
			f.DuplicateDeclaration = true
			return string(slotAdmission(f))
		}, string(SlotHold)},
		{"并发轻重档评估", func() string { return string(tierAssessment(tierFixture())) }, string(DecideLight)},
		{"并发校正规则版本", func() string {
			return string(tierCorrection(TierFacts{
				CorrectionOnlyFuture: true, CorrectionAuditVersion: true,
			}))
		}, string(DecideCorrection)},
		{"并发大规模候选分批", func() string {
			f := pullFixture()
			f.Candidates = 1200
			return string(batchPullStep(f))
		}, string(PullBatch)},
		{"并发稳定游标续读", func() string {
			got := candidateBatch([]QueueEntry{
				{ID: "b", ReadyAt: at, Sequence: 2},
				{ID: "a", ReadyAt: at, Sequence: 1},
			}, "a")
			if len(got) != 1 || got[0].ID != "b" {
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
				t.Fatalf("并发调度判定出现 %d 次越权或串抢结论", wrong.Load())
			}
		})
	}
}

// TestDispatchGroupCoverage 核对第 6 组表驱动文件、公平状态重启与压测门禁。
func TestDispatchGroupCoverage(t *testing.T) {
	order := schedulerSource(t, "dispatch_order.go")
	gates := schedulerSource(t, "../../docs/gate-pending.md")
	cases := []struct {
		name   string
		source string
		mark   string
	}{
		{"发生竞态表驱动", schedulerSource(t, "occurrence_test.go"), "t.Run("},
		{"派发顺序表驱动", schedulerSource(t, "dispatch_order_test.go"), "t.Run("},
		{"原子占位表驱动", schedulerSource(t, "atomic_slot_test.go"), "t.Run("},
		{"锁档校正表驱动", schedulerSource(t, "tier_assessment_test.go"), "t.Run("},
		{"大规模候选表驱动", schedulerSource(t, "batch_pull_test.go"), "t.Run("},
		{"计划缺口登记表驱动", schedulerSource(t, "plan_gap_test.go"), "t.Run("},
		{"公平状态持久化不重启清零", order, "PersistentState"},
		{"压测阈值待真实冻结", gates, "容量／权重／等待阈值待真实压测冻结"},
		{"单任务不替代多用户压测", gates, "单任务 P0-BG 通过不替代多用户压测"},
		{"压测条目未提级", gates, "`REL-05`／`BG-M04` 与后台多用户压测：未验"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(tc.source, tc.mark) {
				t.Fatalf("第 6 组覆盖口径缺失：%s", tc.mark)
			}
		})
	}
}
