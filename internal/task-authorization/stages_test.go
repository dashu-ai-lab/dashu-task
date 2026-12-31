package taskauthorization

// 本文件用表驱动 t.Run 核对三类判定、零值三态与可信作用域／引用关联（7.1）。
// 覆盖自报主体、跨租户／环境／泳道匹配、旧版本或错误摘要、缺字段引用五类反例。
// 断言只证明开发线静态与隔离行为，不作联签、真实联验或生产放行证据。

import (
	"os"
	"strings"
	"testing"
)

// authorizationSource 读取授权模块或相邻模块的源码，供分层红线核对。
func authorizationSource(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// stageFixture 构造提交准入且作用域、确切引用与现时事实齐备的登记。
func stageFixture() StageFacts {
	scope := Scope{"tenant", "prod", "employee", "device", "lane"}
	return StageFacts{
		Stage: StageAdmission, Subject: scope, FactScope: scope,
		HasMaterial: true, Material: Ref{"a", "v1", "digest-a"}, CurrentFacts: true,
	}
}

// TestScopeIsolation 核对五维作用域逐维独立隔离。
func TestScopeIsolation(t *testing.T) {
	base := Scope{"tenant", "prod", "employee", "device", "lane"}
	cases := []struct {
		name   string
		change func(*Scope)
		want   bool
	}{
		{"五维一致", func(*Scope) {}, true},
		{"跨租户", func(s *Scope) { s.Tenant = "other" }, false},
		{"跨环境", func(s *Scope) { s.Environment = "dev" }, false},
		{"跨员工", func(s *Scope) { s.Employee = "other" }, false},
		{"跨设备", func(s *Scope) { s.Device = "other" }, false},
		{"跨泳道", func(s *Scope) { s.Lane = "other" }, false},
		{"零值范围", func(s *Scope) { *s = Scope{} }, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fact := base
			tc.change(&fact)
			if got := scopeIsolated(base, fact); got != tc.want {
				t.Fatalf("可信作用域隔离不符：%v", fact)
			}
		})
	}
}

// TestRefBinding 核对材料三字段共同关联键。
func TestRefBinding(t *testing.T) {
	base := Ref{"a", "v1", "digest-a"}
	cases := []struct {
		name   string
		change func(*Ref)
		want   bool
	}{
		{"三字段齐备", func(*Ref) {}, true},
		{"缺对象 ID", func(r *Ref) { r.ID = "" }, false},
		{"缺版本", func(r *Ref) { r.Version = "" }, false},
		{"缺摘要", func(r *Ref) { r.Digest = "" }, false},
		{"零值引用", func(r *Ref) { *r = Ref{} }, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := base
			tc.change(&r)
			if got := refBound(r); got != tc.want {
				t.Fatalf("材料引用关联不符：%v", r)
			}
		})
	}
}

// TestStageDecision 核对各阶段重新判定与五类反例被拒且不继续。
func TestStageDecision(t *testing.T) {
	base := stageFixture()
	cases := []struct {
		name   string
		change func(*StageFacts)
		want   Decision
	}{
		{"提交准入现时判定", func(*StageFacts) {}, Decision{Allow, Eligible}},
		{"执行期重新判定", func(f *StageFacts) { f.Stage = StageExecution }, Decision{Allow, Eligible}},
		{"成果读回重新判定", func(f *StageFacts) { f.Stage = StageResultRead }, Decision{Allow, Eligible}},
		{"零值事实不意外放行", func(f *StageFacts) { *f = StageFacts{} }, Decision{}},
		{"零值阶段保持未确定", func(f *StageFacts) { f.Stage = StageUndetermined }, Decision{}},
		{"复用上次决定", func(f *StageFacts) { f.DecisionReused = true }, Decision{}},
		{"事实非现时读取", func(f *StageFacts) { f.CurrentFacts = false }, Decision{}},
		{"自报主体被拒", func(f *StageFacts) { f.SelfReportedSubject = true }, Decision{Deny, Ineligible}},
		{"跨租户匹配被拒", func(f *StageFacts) { f.FactScope.Tenant = "other" }, Decision{Deny, Ineligible}},
		{"跨环境匹配被拒", func(f *StageFacts) { f.FactScope.Environment = "dev" }, Decision{Deny, Ineligible}},
		{"跨泳道匹配被拒", func(f *StageFacts) { f.FactScope.Lane = "other" }, Decision{Deny, Ineligible}},
		{"只给对象 ID", func(f *StageFacts) {
			f.Material = Ref{ID: "a"}
		}, Decision{Undetermined, UnknownEvidence}},
		{"旧版本被当作有效证据", func(f *StageFacts) {
			f.RefMissingVersion = true
		}, Decision{Undetermined, UnknownEvidence}},
		{"相同版本错误摘要", func(f *StageFacts) {
			f.RefWrongDigest = true
		}, Decision{Undetermined, UnknownEvidence}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := base
			tc.change(&f)
			if got := stageDecision(f); got != tc.want {
				t.Fatalf("阶段判定不符：%+v != %+v", got, tc.want)
			}
		})
	}
}

// TestStageRedLines 核对现有值模型与防腐层的静态边界。
func TestStageRedLines(t *testing.T) {
	admission := authorizationSource(t, "admission.go")
	adapter := authorizationSource(t, "../task-coordinator/authorization_adapter.go")
	cases := []struct {
		name   string
		source string
		mark   string
	}{
		{"内部三态零值", admission, "Undetermined Outcome = iota"},
		{"Reason 安全类别", admission, "UnknownEvidence Reason = iota"},
		{"五维可信作用域", admission, "Tenant, Environment, Employee, Device, Lane string"},
		{"材料三字段", admission, "type Ref struct{ ID, Version, Digest string }"},
		{"决定不作可复用凭证", admission, "仅对当次事实读取有效"},
		{"资格事实每次读取", adapter, "每次读取项目内可用模式"},
		{"不复用先前允许决定", adapter, "不能复用先前的允许决定"},
		{"范围显式复制", adapter, "func admissionRequest("},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(tc.source, tc.mark) {
				t.Fatalf("授权阶段边界缺失：%s", tc.mark)
			}
		})
	}
}
