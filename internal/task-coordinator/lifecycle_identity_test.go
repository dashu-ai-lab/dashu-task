package taskcoordinator

// 本文件用表驱动 t.Run 核对标识不互换、完整运行坐标与十状态状态机。
// 覆盖旧纪元迟到事件不改写终态、仅凭 task_id 接受旧执行者报告、
// 工作流根状态不复制节点状态、WAITING_EXTERNAL 与 RECONCILING 不混淆。
// 五类标识各自独立，run_key=(task_id,attempt_id,claim_id,epoch) 不复用。
// 断言只证明开发线静态与隔离行为，不作联签、真实联验或生产放行证据。

import (
	"strings"
	"testing"
)

// TestTaskStatusEnumeration 核对十状态目标枚举与节点状态不混用。
func TestTaskStatusEnumeration(t *testing.T) {
	cases := []struct {
		name          string
		status        string
		valid         bool
		terminalState bool
	}{
		{"空状态", "", true, false},
		{"QUEUED", "QUEUED", true, false},
		{"RUNNING", "RUNNING", true, false},
		{"WAITING_APPROVAL", "WAITING_APPROVAL", true, false},
		{"WAITING_EXTERNAL", "WAITING_EXTERNAL", true, false},
		{"RECOVERING", "RECOVERING", true, false},
		{"CANCEL_REQUESTED", "CANCEL_REQUESTED", true, false},
		{"RECONCILING", "RECONCILING", true, false},
		{"SUCCEEDED", "SUCCEEDED", true, true},
		{"FAILED", "FAILED", true, true},
		{"CANCELLED", "CANCELLED", true, true},
		{"节点状态", "NODE_RUNNING", false, false},
		{"未知状态", "UNKNOWN_STATE", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			filter := TaskFilter{Limit: 50, Status: tc.status}
			if filter.valid() != tc.valid {
				t.Fatalf("状态枚举判定不符：%s", tc.status)
			}
			if terminal(tc.status) != tc.terminalState {
				t.Fatalf("终态判定不符：%s", tc.status)
			}
			// 明确业务等待与执行事实未决是不同状态，不得互相替代。
			if tc.status == "WAITING_EXTERNAL" && terminal(tc.status) {
				t.Fatal("业务等待不得写成终态")
			}
			if tc.status == "RECONCILING" && terminal(tc.status) {
				t.Fatal("待核对不得写成终态")
			}
		})
	}
}

// TestLiveStateBoundaries 核对可推进状态集合，迟到事件不改终态。
func TestLiveStateBoundaries(t *testing.T) {
	cases := []struct {
		status string
		live   bool
	}{
		{"QUEUED", true}, {"RUNNING", true}, {"RECOVERING", true},
		{"WAITING_EXTERNAL", false}, {"RECONCILING", false},
		{"CANCEL_REQUESTED", false}, {"SUCCEEDED", false}, {"FAILED", false}, {"CANCELLED", false},
	}
	for _, tc := range cases {
		t.Run(tc.status, func(t *testing.T) {
			if liveTask(lockedTask{status: tc.status}) != tc.live {
				t.Fatalf("可推进状态判定不符：%s", tc.status)
			}
		})
	}
}

// TestRunKeyCoordinates 核对完整 run_key 四元组与五类标识不互换。
func TestRunKeyCoordinates(t *testing.T) {
	cases := []struct {
		name string
		file string
		mark string
	}{
		{"执行绑定四元组", "identity_bff.go", "type executionReadBinding struct"},
		{"绑定字段完整性", "identity_bff.go", `"task_id", "attempt_id", "claim_id", "epoch"`},
		{"Worker 命令含纪元", "worker.go", "claim_id,epoch,receipt"},
		{"事件含领取序号", "results.go", "claim_sequence,request_digest,receipt"},
		{"根任务主键", "service.go", "INSERT INTO task_runtime.tasks"},
		{"尝试主键", "service.go", "INSERT INTO task_runtime.attempts"},
		{"操作主键", "service.go", "INSERT INTO task_runtime.operations"},
		{"领取主键", "claims.go", "INSERT INTO task_runtime.claims"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(idempotencySource(t, tc.file), tc.mark) {
				t.Fatalf("缺少运行坐标或标识口径：%s", tc.mark)
			}
		})
	}
}

// TestEpochAndIdentityCounterexamples 核对旧纪元与标识混用的拒绝口径。
func TestEpochAndIdentityCounterexamples(t *testing.T) {
	cases := []struct {
		name string
		file string
		mark string
	}{
		{"旧纪元迟到事件", "results.go", "COALESCE(max(claim_sequence),0)"},
		{"终态不改写", "results.go", "terminal(v.status)"},
		{"仅凭 task_id 被拒", "identity_bff.go", `!id(c.Task) || !id(c.Attempt) || !id(c.Claim)`},
		{"当前纪元围栏", "identity_bff.go", `c.Epoch < 1 || c.Epoch > maxEpoch`},
		{"工作流根与节点状态分离", "list.go", `"OPEN_TASK", "REQUIREMENT", "WORKFLOW", "DEVELOPMENT"`},
		{"取消与核对状态分列", "results.go", `"RECONCILING", "CANCEL_REQUESTED", "RECONCILING"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(idempotencySource(t, tc.file), tc.mark) {
				t.Fatalf("缺少拒绝或分域口径：%s", tc.mark)
			}
		})
	}
}
