package taskcoordinator

// 本文件用表驱动 t.Run 核对取消三事实、停止确认与未决结果核对（4.4）。
// 覆盖 CANCEL_REQUESTED 不显示已取消、未知用量不按零结算、
// 无 Harness 领取不证明 Engine 未启动、取消后不新派发与原尝试查派发事实。
// 断言只证明开发线静态与隔离行为，不作联签、真实联验或生产放行证据。

import (
	"strings"
	"testing"
)

// cancellationFixture 构造三事实均已确认且用量已知的核对事实。
func cancellationFixture() CancellationFacts {
	return CancellationFacts{
		ExecutionStopped: FactConfirmed,
		TaskCancelled:    FactConfirmed,
		MeteringSettled:  FactConfirmed,
		UsageKnown:       true,
	}
}

// TestCancellationThreeFacts 核对三事实须分别确认才推进取消终态。
func TestCancellationThreeFacts(t *testing.T) {
	base := cancellationFixture()
	cases := []struct {
		name       string
		change     func(*CancellationFacts)
		wantStatus string
		wantStage  string
	}{
		{"三事实均确认", func(*CancellationFacts) {}, statusCancelled, statusCancelled},
		{"执行已停止未知", func(f *CancellationFacts) {
			f.ExecutionStopped = FactUnknown
		}, statusReconciling, statusCancelRequested},
		{"执行未停止", func(f *CancellationFacts) {
			f.ExecutionStopped = FactDenied
		}, statusCancelRequested, statusCancelRequested},
		{"取消终态未知", func(f *CancellationFacts) {
			f.TaskCancelled = FactUnknown
		}, statusCancelRequested, statusCancelRequested},
		{"计量未确认", func(f *CancellationFacts) {
			f.MeteringSettled = FactUnknown
		}, statusCancelRequested, statusCancelRequested},
		{"用量未知", func(f *CancellationFacts) {
			f.UsageKnown = false
		}, statusCancelRequested, statusCancelRequested},
		{"零值事实不误放行", func(f *CancellationFacts) {
			*f = CancellationFacts{}
		}, statusReconciling, statusCancelRequested},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := base
			tc.change(&f)
			status, stage := cancellationOutcome(f)
			if status != tc.wantStatus || stage != tc.wantStage {
				t.Fatalf("取消三事实判定不符：%s/%s != %s/%s",
					status, stage, tc.wantStatus, tc.wantStage)
			}
			if tc.wantStatus != statusCancelled && terminal(status) {
				t.Fatal("取消受理不得写成终态")
			}
		})
	}
}

// TestCancellationSettlement 核对未知用量不按零结算。
func TestCancellationSettlement(t *testing.T) {
	base := cancellationFixture()
	cases := []struct {
		name    string
		change  func(*CancellationFacts)
		wantErr bool
	}{
		{"计量与用量均确认", func(*CancellationFacts) {}, false},
		{"计量未知", func(f *CancellationFacts) { f.MeteringSettled = FactUnknown }, true},
		{"计量未成立", func(f *CancellationFacts) { f.MeteringSettled = FactDenied }, true},
		{"用量未知", func(f *CancellationFacts) { f.UsageKnown = false }, true},
		{"零值事实", func(f *CancellationFacts) { *f = CancellationFacts{} }, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := base
			tc.change(&f)
			if err := cancellationSettlement(f); (err != nil) != tc.wantErr {
				t.Fatalf("结算判定不符：%v", err)
			}
			if tc.wantErr {
				if _, stage := cancellationOutcome(f); stage == statusCancelled {
					t.Fatal("未知用量不得写成已取消")
				}
			}
		})
	}
}

// TestWorkflowDispatchCoordinate 核对工作流取消按原尝试查派发事实。
func TestWorkflowDispatchCoordinate(t *testing.T) {
	cases := []struct {
		name    string
		task    string
		attempt string
		wantErr bool
	}{
		{"原任务原尝试", "task-1", "attempt-1", false},
		{"缺 task_id", "", "attempt-1", true},
		{"缺 attempt_id", "task-1", "", true},
		{"畸形标识", "task 1", "attempt-1", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := workflowDispatchCoordinate(tc.task, tc.attempt)
			if (err != nil) != tc.wantErr {
				t.Fatalf("派发事实坐标判定不符：%v", err)
			}
			if err == nil && got != tc.task+dispatchFactSeparator+tc.attempt {
				t.Fatalf("事实键须绑定原任务与原尝试，且不含 HTTP 路径：%s", got)
			}
		})
	}
}

// TestCancellationRedLines 核对取消顺序、三事实与不新派发的现有装配口径。
func TestCancellationRedLines(t *testing.T) {
	cancel := functionBody(t, "results.go", "func (s *Service) Cancel(")
	state := functionBody(t, "results.go", "func cancellationState(")
	write := functionBody(t, "results.go", "func (s *Service) currentForWrite(")
	dispatch := idempotencySource(t, "workflow_dispatch_record.go")
	cases := []struct {
		name   string
		source string
		mark   string
		ban    bool
	}{
		{"取消先验权",
			cancel[:strings.Index(cancel, "cancellationState(")],
			"s.authorize(ctx, p, action, task)", false},
		{"取消请求中不重复副作用", cancel, `v.status == "CANCEL_REQUESTED"`, false},
		{"终态或请求中只收口", cancel, "return s.finishState", false},
		{"取消事件持久登记", cancel, `"CANCEL_REQUESTED", reason`, false},
		{"非 Harness 不查领取历史", state[:strings.Index(state, "if v.status == \"QUEUED\"")],
			"!isHarnessCancellation(v.input)", false},
		{"工作流未绑定按原尝试保持待核对", state, `"RECONCILING", "CANCEL_REQUESTED", "RECONCILING"`, false},
		{"Harness 领取只证明未发放资格", state, "task_runtime.claims", false},
		{"取消后不新写副作用", write, "!liveTask(v)", false},
		{"取消例外只给取消动作", write, "allowCancel && v.status", false},
		{"派发事实按最高尝试序号", dispatch, "ORDER BY ordinal DESC LIMIT 1", false},
		{"派发前锁原任务", dispatch, "FOR UPDATE", false},
		{"派发只在可推进状态", dispatch, `status IN ('QUEUED','RUNNING','RECOVERING')`, false},
		{"取消请求中不在派发状态集合", dispatch, "CANCEL_REQUESTED", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if strings.Contains(tc.source, tc.mark) == tc.ban {
				t.Fatalf("取消红线不符：%s / 禁止=%v", tc.mark, tc.ban)
			}
		})
	}
}
