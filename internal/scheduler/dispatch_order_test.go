package scheduler

// 本文件用表驱动 t.Run 核对可领取筛选、两档容量、就绪排序与分层公平（6.2）。
// 覆盖不用 updated_at、故障恢复不混入新派发、加急洪峰下的等待保护、
// 组织 → 项目 → 用户逐层选择与加权虚拟运行时间用量口径。
// 断言只证明开发线静态与隔离行为，不作联签、真实联验或生产放行证据。

import (
	"strings"
	"testing"
	"time"
)

// schedulerCode 剥离整行注释，供代码级禁用标记核对。
func schedulerCode(source string) string {
	var lines []string
	for _, line := range strings.Split(source, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "//") {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

// readinessBase 构造作用域、能力、状态、授权、租约与就绪索引齐备的登记。
func readinessBase() ReadinessFacts {
	return ReadinessFacts{
		ScopeMatches: true, WorkerCapable: true, TaskStateRunnable: true,
		CurrentAuthorized: true, LeaseValid: true, ReadyIndexHit: true, QuotaKept: true,
	}
}

// fairnessBase 构造可执行后代、持久基线、执行位时长与预记校正齐备的登记。
func fairnessBase() FairnessFacts {
	return FairnessFacts{
		RunnableDescendants: true, Level: LevelOrganization, BaselineKept: true,
		PersistentState: true, UsageIsSlotDuration: true, PrebookedOnClaim: true,
	}
}

// TestTierCapacityStep 核对两档保留位不可外借与共享容量余量。
func TestTierCapacityStep(t *testing.T) {
	base := TierCapacity{Tier: TierHeavy, Reserved: 2, Shared: 4, Used: 1, LockedAtClaim: true}
	cases := []struct {
		name   string
		change func(*TierCapacity)
		want   CapacityStep
	}{
		{"重档保留位可用", func(*TierCapacity) {}, CapacityAllow},
		{"轻档保留位可用", func(c *TierCapacity) { c.Tier = TierLight }, CapacityAllow},
		{"保留位用尽动用共享容量", func(c *TierCapacity) {
			c.Used, c.SharedUsed = 2, 3
		}, CapacityAllow},
		{"保留位与共享容量均用尽", func(c *TierCapacity) {
			c.Used, c.SharedUsed = 2, 4
		}, CapacityHold},
		{"领取重新估档", func(c *TierCapacity) { c.LockedAtClaim = false }, CapacityHold},
		{"未知档位", func(c *TierCapacity) { c.Tier = "PILOT" }, CapacityHold},
		{"负占用不补造", func(c *TierCapacity) { c.Used = -1 }, CapacityHold},
		{"零值事实不越权", func(c *TierCapacity) { *c = TierCapacity{} }, CapacityHold},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := base
			tc.change(&c)
			if got := tierCapacityStep(c); got != tc.want {
				t.Fatalf("档位容量结论不符：%s != %s", got, tc.want)
			}
		})
	}
}

// TestReadinessStep 核对筛选、恢复隔离与依据不可确认时关闭派发。
func TestReadinessStep(t *testing.T) {
	base := readinessBase()
	cases := []struct {
		name   string
		change func(*ReadinessFacts)
		want   ReadinessStep
	}{
		{"事实齐备进入排序", func(*ReadinessFacts) {}, ReadinessCandidate},
		{"作用域不匹配跳过", func(f *ReadinessFacts) { f.ScopeMatches = false }, ReadinessSkip},
		{"Worker 能力不适配跳过", func(f *ReadinessFacts) { f.WorkerCapable = false }, ReadinessSkip},
		{"任务状态不可领取跳过", func(f *ReadinessFacts) { f.TaskStateRunnable = false }, ReadinessSkip},
		{"当前授权未通过跳过", func(f *ReadinessFacts) { f.CurrentAuthorized = false }, ReadinessSkip},
		{"租约失效跳过", func(f *ReadinessFacts) { f.LeaseValid = false }, ReadinessSkip},
		{"命中索引不等于领取权", func(f *ReadinessFacts) { f.ReadyIndexHit = false }, ReadinessSkip},
		{"审批依赖等待跳过", func(f *ReadinessFacts) { f.ApprovalWait = true }, ReadinessSkip},
		{"故障恢复不混入新派发", func(f *ReadinessFacts) { f.RecoveryInProgress = true }, ReadinessSkip},
		{"上层份额或容量未守住", func(f *ReadinessFacts) { f.QuotaKept = false }, ReadinessSkip},
		{"等待保护优先于新到加急", func(f *ReadinessFacts) {
			f.Urgent, f.WaitProtected = true, true
		}, ReadinessSkip},
		{"加急不越过份额仍可排序", func(f *ReadinessFacts) { f.Urgent = true }, ReadinessCandidate},
		{"授权依据不可确认关闭派发", func(f *ReadinessFacts) {
			f.AuthorityUnknown = true
		}, ReadinessClose},
		{"零值事实不补造", func(f *ReadinessFacts) { *f = ReadinessFacts{} }, ReadinessSkip},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := base
			tc.change(&f)
			if got := readinessStep(f); got != tc.want {
				t.Fatalf("可领取筛选结论不符：%s != %s", got, tc.want)
			}
		})
	}
}

// TestQueueOrder 核对按就绪时间与稳定序号排序且不改写入参。
func TestQueueOrder(t *testing.T) {
	early := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	late := early.Add(time.Second)
	entries := []QueueEntry{
		{ID: "late-2", ReadyAt: late, Sequence: 2},
		{ID: "early-9", ReadyAt: early, Sequence: 9},
		{ID: "late-1", ReadyAt: late, Sequence: 1},
		{ID: "early-3", ReadyAt: early, Sequence: 3},
	}
	cases := []struct {
		name string
		want []string
	}{
		{"就绪时间优先稳定序号次之", []string{"early-3", "early-9", "late-1", "late-2"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := queueOrder(entries)
			if len(got) != len(tc.want) {
				t.Fatal("排序结果数量不符")
			}
			for i, id := range tc.want {
				if got[i].ID != id {
					t.Fatalf("排序次序不符：%s != %s", got[i].ID, id)
				}
			}
			if entries[0].ID != "late-2" {
				t.Fatal("排序不得改写传入的候选切片")
			}
		})
	}
}

// TestFairnessChoiceAndRuntime 核对逐层选择、用量口径与加权虚拟运行时间。
func TestFairnessChoiceAndRuntime(t *testing.T) {
	base := fairnessBase()
	cases := []struct {
		name   string
		change func(*FairnessFacts)
		want   FairnessStep
	}{
		{"组织层选择", func(*FairnessFacts) {}, FairnessSelect},
		{"项目层选择", func(f *FairnessFacts) { f.Level = LevelProject }, FairnessSelect},
		{"用户层选择", func(f *FairnessFacts) { f.Level = LevelUser }, FairnessSelect},
		{"未知层级保持未决", func(f *FairnessFacts) { f.Level = "SHAPE" }, FairnessHold},
		{"无可领取后代保持未决", func(f *FairnessFacts) {
			f.RunnableDescendants = false
		}, FairnessHold},
		{"空闲组不沿当前基线", func(f *FairnessFacts) { f.BaselineKept = false }, FairnessHold},
		{"重启清零公平状态", func(f *FairnessFacts) { f.PersistentState = false }, FairnessHold},
		{"未预记校正结清", func(f *FairnessFacts) { f.PrebookedOnClaim = false }, FairnessHold},
		{"用量非执行位时长", func(f *FairnessFacts) { f.UsageIsSlotDuration = false }, FairnessHold},
		{"领取次数替代用量", func(f *FairnessFacts) { f.UsageIsClaimCount = true }, FairnessSeal},
		{"用量用于 Token 预算", func(f *FairnessFacts) { f.UsageForTokenBudget = true }, FairnessSeal},
		{"空闲组累积派发机会", func(f *FairnessFacts) { f.IdleCredit = true }, FairnessSeal},
		{"多建项目扩大上层份额", func(f *FairnessFacts) { f.SubgroupsAdded = true }, FairnessSeal},
		{"零值事实不补造", func(f *FairnessFacts) { *f = FairnessFacts{} }, FairnessHold},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := base
			tc.change(&f)
			if got := fairnessChoice(f); got != tc.want {
				t.Fatalf("分层公平结论不符：%s != %s", got, tc.want)
			}
		})
	}
	occupied := 3 * time.Second
	casesRuntime := []struct {
		name  string
		level FairnessLevel
		want  int64
	}{
		{"组织权重", LevelOrganization, 2 * int64(occupied/time.Millisecond)},
		{"项目权重", LevelProject, 2 * projectWeight * int64(occupied/time.Millisecond)},
		{"用户权重", LevelUser, 2 * userWeight * int64(occupied/time.Millisecond)},
		{"零执行位", LevelUser, 0},
	}
	for _, tc := range casesRuntime {
		t.Run(tc.name, func(t *testing.T) {
			slots := int64(2)
			if tc.want == 0 {
				slots = 0
			}
			if got := weightedRuntime(slots, occupied, tc.level); got != tc.want {
				t.Fatalf("加权虚拟运行时间不符：%d != %d", got, tc.want)
			}
		})
	}
}

// TestDispatchOrderRedLines 核对不用 updated_at 与候选不注册的静态红线。
func TestDispatchOrderRedLines(t *testing.T) {
	source := schedulerSource(t, "dispatch_order.go")
	gates := schedulerSource(t, "../../docs/gate-pending.md")
	cases := []struct {
		name   string
		source string
		mark   string
		ban    bool
	}{
		{"锁定档位常量", source, "LockedAtClaim bool", false},
		{"就绪索引与稳定序号", source, "ReadyAt  time.Time", false},
		{"分层权重具名常量", source, "organizationWeight", false},
		{"公平状态持久化登记", source, "PersistentState", false},
		{"不以 updated_at 排队", schedulerCode(source), "updated_at", true},
		{"不按形状选择 PILOT 档", source, `"PILOT"`, true},
		{"11 组门禁仍待决", gates, "GATE_PENDING", false},
		{"多用户压测门禁未提级", gates, "单任务 P0-BG 通过不替代多用户压测", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if strings.Contains(tc.source, tc.mark) == tc.ban {
				t.Fatalf("派发顺序红线不符：%s / 禁止=%v", tc.mark, tc.ban)
			}
		})
	}
}
