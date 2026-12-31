package taskauthorization

// 本文件用表驱动 t.Run 核对权威不可用失败关闭（7.2）。
// 覆盖超时／冲突／新鲜度未知、Modes 为 nil、KnownGroups 为假、
// 静态角色／空材料／本地路径替代权威与演示模式校验被删的反例。
// 断言只证明开发线静态与隔离行为，不作联签、真实联验或生产放行证据。

import (
	"strings"
	"testing"
)

// authorityFixture 构造事实完整、组已知且真实端口已装配的登记。
func authorityFixture() AuthorityFacts {
	return AuthorityFacts{
		EvidenceComplete: true, KnownGroups: true, RealFactPortAssembled: true,
	}
}

// TestAuthorityDecision 核对未知证据与明确拒绝不被互相转换。
func TestAuthorityDecision(t *testing.T) {
	base := authorityFixture()
	cases := []struct {
		name   string
		change func(*AuthorityFacts)
		want   Decision
	}{
		{"事实齐备继续当前阶段", func(*AuthorityFacts) {}, Decision{Allow, Eligible}},
		{"证据缺失保持未确定", func(f *AuthorityFacts) {
			f.EvidenceComplete = false
		}, Decision{Undetermined, UnknownEvidence}},
		{"事实互相冲突保持未确定", func(f *AuthorityFacts) {
			f.EvidenceConflicting = true
		}, Decision{Undetermined, UnknownEvidence}},
		{"上游超时不写 Blocked", func(f *AuthorityFacts) {
			f.UpstreamTimeout, f.ConfirmedBlocked = true, true
		}, Decision{Undetermined, UnknownEvidence}},
		{"目录新鲜度不可核验", func(f *AuthorityFacts) {
			f.FreshnessUnknown = true
		}, Decision{Undetermined, UnknownEvidence}},
		{"Modes 为 nil 不等于无模式", func(f *AuthorityFacts) {
			f.ModesNil = true
		}, Decision{Undetermined, UnknownEvidence}},
		{"KnownGroups 为假不继续", func(f *AuthorityFacts) {
			f.KnownGroups = false
		}, Decision{Undetermined, UnknownEvidence}},
		{"已确认无获准模式", func(f *AuthorityFacts) {
			f.ModesEmptyConfirmed = true
		}, Decision{Deny, Ineligible}},
		{"已确认业务阻断", func(f *AuthorityFacts) {
			f.ConfirmedBlocked = true
		}, Decision{Deny, Ineligible}},
		{"静态角色替代权威", func(f *AuthorityFacts) {
			f.StaticRoleFallback = true
		}, Decision{Deny, Ineligible}},
		{"空材料绕过权限查询", func(f *AuthorityFacts) {
			f.EmptyMaterialFallback = true
		}, Decision{Deny, Ineligible}},
		{"本地路径替代权威", func(f *AuthorityFacts) {
			f.LocalPathFallback = true
		}, Decision{Deny, Ineligible}},
		{"启用演示模式", func(f *AuthorityFacts) {
			f.DemoOriginEnabled = true
		}, Decision{Deny, Ineligible}},
		{"删演示校验后启用", func(f *AuthorityFacts) {
			f.DemoOriginGuardRemoved = true
		}, Decision{Deny, Ineligible}},
		{"真实端口未装配", func(f *AuthorityFacts) {
			f.RealFactPortAssembled = false
		}, Decision{Deny, Ineligible}},
		{"零值事实失败关闭", func(f *AuthorityFacts) { *f = AuthorityFacts{} }, Decision{Deny, Ineligible}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := base
			tc.change(&f)
			if got := authorityDecision(f); got != tc.want {
				t.Fatalf("失败关闭判定不符：%+v != %+v", got, tc.want)
			}
		})
	}
}

// TestAuthorityBlocked 核对超时与未知组不得产生阻断事实。
func TestAuthorityBlocked(t *testing.T) {
	base := authorityFixture()
	base.ConfirmedBlocked = true
	cases := []struct {
		name   string
		change func(*AuthorityFacts)
		want   bool
	}{
		{"已确认阻断", func(*AuthorityFacts) {}, true},
		{"超时不置 Blocked", func(f *AuthorityFacts) { f.UpstreamTimeout = true }, false},
		{"冲突不置 Blocked", func(f *AuthorityFacts) { f.EvidenceConflicting = true }, false},
		{"新鲜度未知不置 Blocked", func(f *AuthorityFacts) { f.FreshnessUnknown = true }, false},
		{"组未知不置 Blocked", func(f *AuthorityFacts) { f.KnownGroups = false }, false},
		{"未确认阻断", func(f *AuthorityFacts) { f.ConfirmedBlocked = false }, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := base
			tc.change(&f)
			if got := authorityBlocked(f); got != tc.want {
				t.Fatalf("阻断事实判定不符：%v", got)
			}
		})
	}
}

// TestFailClosedRedLines 核对现有规则与正式方案的演示模式校验登记。
func TestFailClosedRedLines(t *testing.T) {
	admission := authorizationSource(t, "admission.go")
	adapter := authorizationSource(t, "../task-coordinator/authorization_adapter.go")
	plan := authorizationSource(t, "../../../dashu-document/01-技术方案/大树任务中心服务技术方案-正式版-V1.0.md")
	module := authorizationSource(t, "fail_closed.go")
	cases := []struct {
		name   string
		source string
		mark   string
		ban    bool
	}{
		{"Modes nil 与空切片区分", admission, "Modes 的 nil 表示权威未提供模式事实", false},
		{"KnownGroups 失败关闭", admission, "if !facts.KnownGroups", false},
		{"上游错误收敛", adapter, "func currentEligibilityError(", false},
		{"组未知返回依赖错误", adapter, "func validCurrentGroups(", false},
		{"正式方案仍登记演示校验", plan, "GOVERNANCE_TASK_AUTHORITY_ORIGIN", false},
		{"授权模块不启用演示适配器", module, "GOVERNANCE_TASK_AUTHORITY_ORIGIN", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if strings.Contains(tc.source, tc.mark) == tc.ban {
				t.Fatalf("失败关闭红线不符：%s / 禁止=%v", tc.mark, tc.ban)
			}
		})
	}
}
