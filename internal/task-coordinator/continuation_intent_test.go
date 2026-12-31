package taskcoordinator

// 本文件用表驱动 t.Run 核对同轮唯一送审意图与一次有效续办（4.5）。
// 覆盖退回重提只确认一次、重复或迟到决议不生成第二次续办、撤权／超时不默认通过、
// 原运行未知不新开运行，以及 W3 活动分支消费与 W1 增量不启用。
// 断言只证明开发线静态与隔离行为，不作联签、真实联验或生产放行证据。

import (
	"strings"
	"testing"
)

// submissionFixture 构造一份当前版本、当前办理资格齐全的同轮意图。
func submissionFixture() SubmissionIntent {
	return SubmissionIntent{
		Round: "round-1", Stage: "stage-1", ApprovedVersion: "version-1", Version: "version-1",
		CurrentTodo: true, OldTodoClosed: true, OldDecisionVoid: true, DecisionFresh: true,
	}
}

// TestContinuationOutcome 核对一次续办、原运行推进与未决边界。
func TestContinuationOutcome(t *testing.T) {
	base := submissionFixture()
	cases := []struct {
		name   string
		change func(*SubmissionIntent)
		want   ContinuationStep
	}{
		{"一次有效续办", func(*SubmissionIntent) {}, StepOnce},
		{"原等待仍在只推进原运行", func(v *SubmissionIntent) {
			v.WaitingRunID, v.KnownRunID = "run-1", "run-1"
		}, StepAdvanceOriginalRun},
		{"原运行未知不新开运行", func(v *SubmissionIntent) {
			v.WaitingRunID = "run-1"
		}, StepHold},
		{"原运行错绑", func(v *SubmissionIntent) {
			v.WaitingRunID, v.KnownRunID = "run-1", "run-2"
		}, StepHold},
		{"退回重提旧版本", func(v *SubmissionIntent) { v.Version = "version-0" }, StepHold},
		{"未显式确认完整新版", func(v *SubmissionIntent) { v.ApprovedVersion = "" }, StepHold},
		{"待办不按当前资格", func(v *SubmissionIntent) { v.CurrentTodo = false }, StepHold},
		{"旧待办未关闭", func(v *SubmissionIntent) { v.OldTodoClosed = false }, StepHold},
		{"旧审批仍可决策", func(v *SubmissionIntent) { v.OldDecisionVoid = false }, StepHold},
		{"迟到或重复决议", func(v *SubmissionIntent) { v.DecisionFresh = false }, StepHold},
		{"超时撤权或取消", func(v *SubmissionIntent) {
			v.DecisionFresh, v.OldDecisionVoid = false, false
		}, StepHold},
		{"缺同轮意图", func(v *SubmissionIntent) { v.Round = "" }, StepHold},
		{"缺当前阶段", func(v *SubmissionIntent) { v.Stage = "" }, StepHold},
		{"零值意图不默认通过", func(v *SubmissionIntent) { *v = SubmissionIntent{} }, StepHold},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := base
			tc.change(&v)
			if got := continuationOutcome(v); got != tc.want {
				t.Fatalf("续办判定不符：%s != %s", got, tc.want)
			}
			if got := continuationOutcome(v); got != tc.want {
				t.Fatal("重复判定不得生成第二次续办或默认通过")
			}
		})
	}
}

// TestContinuationScopeBoundaries 核对候选默认关闭与接口范围不扩大。
func TestContinuationScopeBoundaries(t *testing.T) {
	cases := []struct {
		name string
		id   CandidateID
	}{
		{"原窗口与查证", CandidateC02Window},
		{"A0 全域覆盖", CandidateA0Coverage},
		{"工作流权限", CandidateWorkflow5},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if CandidateEnabled(tc.id, true) {
				t.Fatalf("%s 候选不得显式启用", tc.id)
			}
		})
	}
	if len(CandidateRoutes()) != 0 {
		t.Fatal("候选默认关闭时不得注册路由")
	}
}

// TestContinuationRedLines 核对确切版本、唯一意图与试点隔离的现有装配口径。
func TestContinuationRedLines(t *testing.T) {
	check := functionBody(t, "service.go", "func (s *Service) checkContinuation(")
	accept := functionBody(t, "http.go", "func (s *Service) startHTTP(")
	routes := functionBody(t, "http.go", "func (s *Service) mountTaskRoutes(")
	service := idempotencySource(t, "service.go")
	cases := []struct {
		name   string
		source string
		mark   string
		ban    bool
	}{
		{"续办独立读权", check, "actionTaskContinue", false},
		{"当前阶段复核", check, "terminal(parent.Status)", false},
		{"只接受已接纳引用", check, "!accepted[r]", false},
		{"成果权威现时验权", check, "AuthorizeArtifacts", false},
		{"续办独立键域", service, "action = actionTaskContinue", false},
		{"同轮唯一意图", service, "digest([]string{action, cont.Parent, key})", false},
		{"键域绑定确切材料", service, "digest([]any{sub, cont})", false},
		{"普通提交默认不开放续改", accept, "!s.continuationPilot", false},
		{"试点隔离才挂续改入口", routes, "if s.continuationPilot {", false},
		{"不扩大 W1 接口范围", routes, "W1", true},
		{"不启用 W3 活动分支消费", routes, "W3", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if strings.Contains(tc.source, tc.mark) == tc.ban {
				t.Fatalf("续办红线不符：%s / 禁止=%v", tc.mark, tc.ban)
			}
		})
	}
}
