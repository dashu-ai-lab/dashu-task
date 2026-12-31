package scheduler

// 本文件用表驱动 t.Run 核对分批领取、稳定游标与授权关闭边界（6.5）。
// 覆盖超过单批上限仍可出队、一批耗尽不宣称队列为空、
// 独立容量池并行、锁外授权与提交复核、无持队列锁等待远端调用。
// 断言只证明开发线静态与隔离行为，不作联签、真实联验或生产放行证据。

import (
	"strings"
	"testing"
	"time"
)

// pullFixture 构造就绪索引、稳定游标、同池协调与授权复核齐备的登记。
func pullFixture() PullFacts {
	return PullFacts{
		ReadyIndexUsed: true, StableCursor: true, Candidates: 1200,
		IndependentPoolsParallel: true, SamePoolCoordination: true,
		AuthorizationOutsideLock: true, AuthorizationRechecked: true,
		FairnessPersisted: true,
	}
}

// TestBatchPullStep 核对大规模候选与授权失败关闭派发的边界。
func TestBatchPullStep(t *testing.T) {
	base := pullFixture()
	cases := []struct {
		name   string
		change func(*PullFacts)
		want   PullStep
	}{
		{"超单批上限继续分批", func(*PullFacts) {}, PullBatch},
		{"跳过不适配候选继续", func(f *PullFacts) { f.WorkerSkipped = true }, PullBatch},
		{"超大批次拒整轮封闭", func(f *PullFacts) { f.LargeRoundRejected = true }, PullSeal},
		{"跨独立容量池扣位封闭", func(f *PullFacts) { f.CrossPoolCoordination = true }, PullSeal},
		{"授权失败关闭派发", func(f *PullFacts) { f.AuthorizationFailed = true }, PullClose},
		{"授权依据不可确认关闭", func(f *PullFacts) { f.AuthorityUnknown = true }, PullClose},
		{"持队列锁等待远端调用", func(f *PullFacts) {
			f.QueueLockHeldDuringRemote = true
		}, PullClose},
		{"锁内取得在线授权", func(f *PullFacts) {
			f.AuthorizationOutsideLock = false
		}, PullClose},
		{"提交时未复核授权", func(f *PullFacts) {
			f.AuthorizationRechecked = false
		}, PullClose},
		{"缺就绪索引", func(f *PullFacts) { f.ReadyIndexUsed = false }, PullHold},
		{"缺稳定游标", func(f *PullFacts) { f.StableCursor = false }, PullHold},
		{"独立容量池未并行", func(f *PullFacts) {
			f.IndependentPoolsParallel = false
		}, PullHold},
		{"同池未协调扣位", func(f *PullFacts) { f.SamePoolCoordination = false }, PullHold},
		{"重启丢失公平进度", func(f *PullFacts) { f.FairnessPersisted = false }, PullHold},
		{"一批耗尽宣称队列为空", func(f *PullFacts) {
			f.BatchExhaustedDeclaredEmpty = true
		}, PullHold},
		{"零值事实不补造", func(f *PullFacts) { *f = PullFacts{} }, PullClose},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := base
			tc.change(&f)
			if got := batchPullStep(f); got != tc.want {
				t.Fatalf("分批领取结论不符：%s != %s", got, tc.want)
			}
		})
	}
}

// TestCandidateBatch 核对稳定游标续读与超大批次仍可出队。
func TestCandidateBatch(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	entries := make([]QueueEntry, 0, 1200)
	for i := int64(0); i < 1200; i++ {
		entries = append(entries, QueueEntry{ID: string(rune('a' + i%26)),
			ReadyAt: at.Add(time.Duration(i) * time.Millisecond), Sequence: i})
	}
	// 稳定游标用例另用唯一标识，避免与大规模候选的重复标识混淆。
	ordered := make([]QueueEntry, 0, 4)
	for i, id := range []string{"d", "a", "c", "b"} {
		ordered = append(ordered, QueueEntry{ID: id, ReadyAt: at, Sequence: int64(i)})
	}
	cases := []struct {
		name    string
		entries []QueueEntry
		cursor  string
		want    []string
	}{
		{"按稳定序号取首批", ordered, "", []string{"d", "a", "c", "b"}},
		{"稳定游标续读", ordered, "a", []string{"c", "b"}},
		{"末位游标不宣称队列为空", ordered, "b", nil},
		{"未知游标保持未决", ordered, "missing", nil},
		{"超单批上限仍出队", entries, "", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := candidateBatch(tc.entries, tc.cursor)
			if tc.name == "超单批上限仍出队" {
				if len(got) != maxCandidateBatch || got[0].ID != entries[0].ID {
					t.Fatal("超过单批上限须继续出队而非拒绝整轮")
				}
				return
			}
			if len(got) != len(tc.want) {
				t.Fatalf("分批候选数量不符：%d != %d", len(got), len(tc.want))
			}
			for i, id := range tc.want {
				if got[i].ID != id {
					t.Fatalf("稳定游标次序不符：%s != %s", got[i].ID, id)
				}
			}
		})
	}
}

// TestBatchPullRedLines 核对分批领取与压测验收的静态红线。
func TestBatchPullRedLines(t *testing.T) {
	worker := schedulerSource(t, "../task-coordinator/worker.go")
	gates := schedulerSource(t, "../../docs/gate-pending.md")
	cases := []struct {
		name   string
		source string
		mark   string
		ban    bool
	}{
		{"就绪索引分批不跳过锁行", worker, "Does not skip locked rows", false},
		{"候选不宣称队列为空", worker, "truly empty queue", false},
		{"压测验收未提级", gates, "单任务 P0-BG 通过不替代多用户压测", false},
		{"不持队列锁等待远端", schedulerCode(schedulerSource(t, "batch_pull.go")), "http.NewRequest", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if strings.Contains(tc.source, tc.mark) == tc.ban {
				t.Fatalf("分批领取红线不符：%s / 禁止=%v", tc.mark, tc.ban)
			}
		})
	}
}
