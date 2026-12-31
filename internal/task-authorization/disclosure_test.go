package taskauthorization

// 本文件用表驱动 t.Run 核对安全拒绝类别、重新判定与脱敏（7.4）。
// 覆盖对象不存在／撤权／无权三类同等拒绝、判定缓存复用被拒、
// 令牌／密钥／敏感原文／上游详情不进日志追踪与响应。
// 断言只证明开发线静态与隔离行为，不作联签、真实联验或生产放行证据。

import (
	"strings"
	"testing"
)

// TestSafeReasonAndMaterialRejection 核对拒绝类别与统一提示口径。
func TestSafeReasonAndMaterialRejection(t *testing.T) {
	for _, tc := range []struct {
		name string
		got  Reason
		want bool
	}{
		{"未知证据", UnknownEvidence, true},
		{"可准入", Eligible, true},
		{"资格不符", Ineligible, true},
		{"材料不可用", MaterialUnavailable, true},
		{"未登记类别", MaterialUnavailable + 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if safeReason(tc.got) != tc.want {
				t.Fatalf("拒绝类别不符：%d", tc.got)
			}
		})
	}
	cases := []struct {
		name string
		fact MaterialRejectionFacts
		want Decision
	}{
		{"对象不存在", MaterialRejectionFacts{ObjectMissing: true}, Decision{Deny, MaterialUnavailable}},
		{"已被撤权", MaterialRejectionFacts{AccessRevoked: true}, Decision{Deny, MaterialUnavailable}},
		{"当前主体无权", MaterialRejectionFacts{SubjectUnauthorized: true}, Decision{Deny, MaterialUnavailable}},
		{"三类并列仍统一", MaterialRejectionFacts{
			ObjectMissing: true, AccessRevoked: true, SubjectUnauthorized: true,
		}, Decision{Deny, MaterialUnavailable}},
		{"证据不可核验", MaterialRejectionFacts{EvidenceUnknown: true}, Decision{Undetermined, UnknownEvidence}},
		{"无拒绝事实", MaterialRejectionFacts{}, Decision{Allow, Eligible}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := materialRejection(tc.fact); got != tc.want {
				t.Fatalf("材料拒绝类别不符：%+v != %+v", got, tc.want)
			}
		})
	}
}

// TestDisclosureDecision 核对重新判定与脱敏断言。
func TestDisclosureDecision(t *testing.T) {
	base := DisclosureFacts{Rejudged: true}
	cases := []struct {
		name   string
		change func(*DisclosureFacts)
		want   Decision
	}{
		{"重新判定且无泄露", func(*DisclosureFacts) {}, Decision{Allow, Eligible}},
		{"复用缓存判定", func(f *DisclosureFacts) {
			f.DecisionCached = true
		}, Decision{Undetermined, UnknownEvidence}},
		{"未重新判定", func(f *DisclosureFacts) {
			f.Rejudged = false
		}, Decision{Undetermined, UnknownEvidence}},
		{"落令牌", func(f *DisclosureFacts) { f.TokenLogged = true }, Decision{Deny, Ineligible}},
		{"落密钥", func(f *DisclosureFacts) { f.SecretLogged = true }, Decision{Deny, Ineligible}},
		{"落敏感原文", func(f *DisclosureFacts) { f.SensitiveTextLogged = true }, Decision{Deny, Ineligible}},
		{"返回上游详情", func(f *DisclosureFacts) { f.UpstreamDetailLogged = true }, Decision{Deny, Ineligible}},
		{"披露对象存在性", func(f *DisclosureFacts) {
			f.ObjectExistenceRevealed = true
		}, Decision{Deny, Ineligible}},
		{"零值事实失败关闭", func(f *DisclosureFacts) {
			*f = DisclosureFacts{}
		}, Decision{Undetermined, UnknownEvidence}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := base
			tc.change(&f)
			if got := disclosureDecision(f); got != tc.want {
				t.Fatalf("脱敏边界判定不符：%+v != %+v", got, tc.want)
			}
		})
	}
}

// TestDisclosureRedLines 核对现有响应与防腐层的脱敏红线。
func TestDisclosureRedLines(t *testing.T) {
	admission := authorizationSource(t, "admission.go")
	adapter := authorizationSource(t, "../task-coordinator/authorization_adapter.go")
	wire := authorizationSource(t, "../task-coordinator/wire.go")
	http := authorizationSource(t, "../task-coordinator/http.go")
	failureBody := http[strings.Index(http, "func failure("):]
	if next := strings.Index(failureBody, "\nfunc "); next >= 0 {
		failureBody = failureBody[:next]
	}
	cases := []struct {
		name   string
		source string
		mark   string
		ban    bool
	}{
		{"安全拒绝类别登记", admission, "MaterialUnavailable", false},
		{"决定不作可复用凭证", admission, "不是可复用的授权凭证", false},
		{"统一材料提示", adapter, "部分任务材料不可用，请检查材料引用。", false},
		{"丢弃上游错误细节", adapter, "func currentEligibilityError(", false},
		{"不披露材料版本或 ACL", adapter, "不泄露具体材料、版本或源系统 ACL", false},
		{"三字段信封", wire, "func PublicWire(", false},
		{"错误响应取码映射", http, "func failure(", false},
		{"响应不落令牌", failureBody, "Authorization", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if strings.Contains(tc.source, tc.mark) == tc.ban {
				t.Fatalf("脱敏红线不符：%s / 禁止=%v", tc.mark, tc.ban)
			}
		})
	}
}
