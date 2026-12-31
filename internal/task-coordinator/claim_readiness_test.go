package taskcoordinator

// 本文件用表驱动 t.Run 核对领取唯一性与 READY 分层（5.1）。
// 覆盖租约到期不自动退役、旧纪元与领取内连续编号、STARTED 固定 1、
// PROGRESS 从 2 起，以及领取不等于 RUNNING 起点、READY 才提交用户指令。
// 断言只证明开发线静态与隔离行为，不作联签、真实联验或生产放行证据。

import (
	"strings"
	"testing"
)

// readinessFixture 构造领取确认、STARTED 已接纳且各事实齐备的登记。
func readinessFixture() ClaimReadiness {
	return ClaimReadiness{
		ClaimConfirmed: true, StartedAccepted: true, CurrentClaim: true,
		Authorization: true, LeaseValid: true, Ready: true,
	}
}

// TestClaimLeaseFence 核对租约到期只触发围栏、不自动退役或释放执行位。
func TestClaimLeaseFence(t *testing.T) {
	cases := []struct {
		name           string
		expired        bool
		isolationReady bool
		want           ClaimFenceStep
	}{
		{"租约有效维持围栏", false, false, FenceContinue},
		{"租约有效证据就绪仍不擅动", false, true, FenceContinue},
		{"到期证据未就绪保留领取", true, false, FenceHold},
		{"到期证据就绪只开放查证", true, true, FenceCheck},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := claimLeaseFence(tc.expired, tc.isolationReady); got != tc.want {
				t.Fatalf("租约围栏判定不符：%s != %s", got, tc.want)
			}
		})
	}
}

// TestClaimEventSequence 核对领取内独立编号空间与跳号拒绝口径。
func TestClaimEventSequence(t *testing.T) {
	cases := []struct {
		name     string
		previous int64
		sequence int64
		kind     string
		wantErr  bool
	}{
		{"STARTED 固定为 1", 0, 1, eventStarted, false},
		{"PROGRESS 从 2 起", 1, 2, eventProgress, false},
		{"PROGRESS 连续接纳", 2, 3, eventProgress, false},
		{"跳号拒绝", 1, 3, eventProgress, true},
		{"回退序号拒绝", 2, 2, eventProgress, true},
		{"首事件不是 STARTED", 0, 1, eventProgress, true},
		{"重复 STARTED", 1, 2, eventStarted, true},
		{"零序号拒绝", 0, 0, eventStarted, true},
		{"未知事件类型", 1, 2, "UNKNOWN", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := claimEventSequence(tc.previous, tc.sequence, tc.kind); (err != nil) != tc.wantErr {
				t.Fatalf("领取内序号判定不符：%v", err)
			}
		})
	}
}

// TestInstructionStep 核对领取确认不等于执行开始与 READY 分层。
func TestInstructionStep(t *testing.T) {
	base := readinessFixture()
	cases := []struct {
		name   string
		change func(*ClaimReadiness)
		want   InstructionStep
	}{
		{"READY 且授权租约齐备", func(*ClaimReadiness) {}, StepAllowInstruction},
		{"领取确认但 STARTED 未核验", func(f *ClaimReadiness) {
			f.StartedAccepted = false
		}, StepRequireStarted},
		{"仅领取未确认", func(f *ClaimReadiness) { f.ClaimConfirmed = false }, StepRequireStarted},
		{"非当前领取或旧纪元", func(f *ClaimReadiness) { f.CurrentClaim = false }, StepHoldInstruction},
		{"当前授权未通过", func(f *ClaimReadiness) { f.Authorization = false }, StepHoldInstruction},
		{"租约失效", func(f *ClaimReadiness) { f.LeaseValid = false }, StepHoldInstruction},
		{"执行方未 READY", func(f *ClaimReadiness) { f.Ready = false }, StepHoldInstruction},
		{"零值事实不预占用量", func(f *ClaimReadiness) { *f = ClaimReadiness{} }, StepRequireStarted},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := base
			tc.change(&f)
			if got := instructionStep(f); got != tc.want {
				t.Fatalf("指令提交判定不符：%s != %s", got, tc.want)
			}
		})
	}
	if stageReady == "" || strings.Contains(idempotencySource(t, "list.go"), stageReady) {
		t.Fatal("READY 是执行事实，不得新增公开 Task.status 枚举")
	}
}

// TestClaimReadinessRedLines 核对现有装配的领取唯一性、纪元围栏与序号校验。
func TestClaimReadinessRedLines(t *testing.T) {
	schema := idempotencySource(t, "../../database/task_runtime/schema.sql")
	event := functionBody(t, "results.go", "func (s *Service) RecordEvent(")
	workerEvent := functionBody(t, "worker_results.go", "func (s *WorkerService) RecordEvent(")
	write := functionBody(t, "results.go", "func (s *Service) currentForWrite(")
	claims := idempotencySource(t, "claims.go")
	cases := []struct {
		name   string
		source string
		mark   string
		ban    bool
	}{
		{"部分唯一索引", schema, "uk_claims_one_current_task_claim", false},
		{"仅未退役领取唯一", schema, "WHERE retired_at IS NULL", false},
		{"当前领取只读未退役行", claims, "retired_at IS NULL", false},
		{"旧纪元与领取围栏", write, "!claimMatches(p, v, c) || c.ID != claim || c.Epoch != epoch", false},
		{"租约有效期围栏", write, "!now.Before(c.Expires)", false},
		{"本机事件集中序号判定", event, "claimEventSequence(previous, event.Sequence, event.Type)", false},
		{"Worker 事件共用序号判定", workerEvent, "claimEventSequence(previous, event.Sequence, event.Type)", false},
		{"本机先验写围栏", event[:strings.Index(event, "claimEventSequence(")], "s.currentForWrite", false},
		{"租约到期不删除领取行", claims, "DELETE FROM task_runtime.claims", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if strings.Contains(tc.source, tc.mark) == tc.ban {
				t.Fatalf("领取红线不符：%s / 禁止=%v", tc.mark, tc.ban)
			}
		})
	}
}
