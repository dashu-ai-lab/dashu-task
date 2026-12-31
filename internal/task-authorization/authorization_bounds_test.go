package taskauthorization

// 本文件用表驱动 t.Run 补齐第 7 组的三态、作用域、失败关闭、
// 受众分域与脱敏边界核对，并覆盖 authorization_adapter.go 的防腐层红线。
// 断言只证明开发线静态与隔离行为，不作联签、真实联验或生产放行证据。

import (
	"strings"
	"testing"
)

// TestAuthorizationDecisionBoundaries 核对四类判定各自独立、互不复用。
func TestAuthorizationDecisionBoundaries(t *testing.T) {
	cases := []struct {
		name string
		got  Decision
	}{
		{"三类判定现时事实", stageDecision(stageFixture())},
		{"权威事实齐备", authorityDecision(authorityFixture())},
		{"执行期持续校验", executionContinuation(continuationFixture())},
		{"重新判定与脱敏", disclosureDecision(DisclosureFacts{Rejudged: true})},
		{"材料统一拒绝类别", materialRejection(MaterialRejectionFacts{ObjectMissing: true})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !safeReason(tc.got.Reason) {
				t.Fatal("判定只表达已登记的安全拒绝类别")
			}
		})
	}
	zero := Decision{}
	casesZero := []struct {
		name string
		got  Decision
	}{
		{"零值阶段判定", stageDecision(StageFacts{})},
		{"零值权威事实", authorityDecision(AuthorityFacts{})},
		{"零值执行期事实", executionContinuation(ContinuationFacts{})},
		{"零值脱敏事实", disclosureDecision(DisclosureFacts{})},
	}
	for _, tc := range casesZero {
		t.Run(tc.name, func(t *testing.T) {
			if tc.got.Outcome == Allow || zero.Outcome != Undetermined {
				t.Fatalf("零值判定不得放行：%+v", tc.got)
			}
		})
	}
}

// TestAuthorizationAdapterRedLines 核对受众分域与防腐层静态边界。
func TestAuthorizationAdapterRedLines(t *testing.T) {
	identity := authorizationSource(t, "../task-coordinator/identity_scope.go")
	adapter := authorizationSource(t, "../task-coordinator/authorization_adapter.go")
	conflicts := authorizationSource(t, "../../docs/conflict-register.md")
	stage := authorizationSource(t, "stages.go")
	cases := []struct {
		name   string
		source string
		mark   string
		ban    bool
	}{
		{"宿主受众与阶段同核验", identity, "func verifyAudiencePhase(", false},
		{"CONFIRM 阶段常量", identity, `phaseConfirm`, false},
		{"EXECUTE 阶段常量", identity, `phaseExecute`, false},
		{"DEBUG／RELEASE 分域", identity, "func verifyInputPurpose(", false},
		{"五维作用域显式复制", adapter, "func admissionRequest(", false},
		{"材料规则只在授权域维护", adapter, "材料规则只在授权模块维护", false},
		{"决定语义投影", adapter, "func projectAdmission(", false},
		{"防腐层不签令牌", adapter, "jwt.", true},
		{"归属类授权边界说明", conflicts, "task-authorization` 归属边界（归属类附条）", false},
		{"受众分域台账登记", conflicts, "`DEBUG`／`RELEASE` 分域由边界适配器核验", false},
		{"脱敏台账登记", conflicts, "不落令牌、密钥、敏感原文或上游详情", false},
		{"授权模块不持数据库", stage, "database/sql", true},
		{"授权模块不持 HTTP 入口", stage, "net/http", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if strings.Contains(tc.source, tc.mark) == tc.ban {
				t.Fatalf("授权边界红线不符：%s / 禁止=%v", tc.mark, tc.ban)
			}
		})
	}
}
