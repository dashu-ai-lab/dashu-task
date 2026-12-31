package scheduler

// 本文件用表驱动 t.Run 核对轻重档评估与执行后校正（6.4）。
// 覆盖最坏允许路径、Harness 硬约束、P50/P95/P99 尾部超限、
// 版本变化、样本不足、无法证明安全边界不派发与校正规则版本。
// 断言只证明开发线静态与隔离行为，不作联签、真实联验或生产放行证据。

import (
	"strings"
	"testing"
)

// tierFixture 构造模板约束、最坏路径、轻档硬门槛与可验证硬边界齐备的登记。
func tierFixture() TierFacts {
	return TierFacts{
		TemplateConstraint: true, InputScopeBound: true, WorstAllowedPath: true,
		LightHardLimit: true, VerifiableHardBoundary: true,
	}
}

// TestTierAssessment 核对受理前定档不靠均值、不盲用旧样本。
func TestTierAssessment(t *testing.T) {
	base := tierFixture()
	cases := []struct {
		name   string
		change func(*TierFacts)
		want   TierDecision
	}{
		{"可验证硬边界进轻档", func(*TierFacts) {}, DecideLight},
		{"足够同类证据进轻档", func(f *TierFacts) {
			f.VerifiableHardBoundary, f.SameKindEvidence = false, true
		}, DecideLight},
		{"Harness 硬约束进轻档", func(f *TierFacts) {
			f.WorstAllowedPath, f.HarnessEnforceable = false, true
		}, DecideLight},
		{"尾部超限按重档", func(f *TierFacts) { f.TailExceeds = true }, DecideHeavy},
		{"只凭历史均值按重档", func(f *TierFacts) { f.MeanOnlyEvidence = true }, DecideHeavy},
		{"版本变化按重档", func(f *TierFacts) { f.VersionChanged = true }, DecideHeavy},
		{"样本不足按重档", func(f *TierFacts) { f.SamplesInsufficient = true }, DecideHeavy},
		{"轻档硬门槛未满足", func(f *TierFacts) { f.LightHardLimit = false }, DecideHeavy},
		{"证据与硬边界均无", func(f *TierFacts) {
			f.VerifiableHardBoundary = false
		}, DecideHeavy},
		{"无法证明安全边界不派发", func(f *TierFacts) {
			f.SafetyBoundaryUnknown = true
		}, DecideNoDispatch},
		{"缺模板约束不派发", func(f *TierFacts) {
			f.TemplateConstraint = false
		}, DecideNoDispatch},
		{"缺输入范围不派发", func(f *TierFacts) {
			f.InputScopeBound = false
		}, DecideNoDispatch},
		{"无最坏路径或硬约束不派发", func(f *TierFacts) {
			f.WorstAllowedPath = false
		}, DecideNoDispatch},
		{"静默延长在途任务不派发", func(f *TierFacts) { f.ExtendInFlight = true }, DecideNoDispatch},
		{"自动重跑不派发", func(f *TierFacts) { f.AutoRerun = true }, DecideNoDispatch},
		{"反改在途分档不派发", func(f *TierFacts) { f.RestageInFlight = true }, DecideNoDispatch},
		{"零值事实不补造", func(f *TierFacts) { *f = TierFacts{} }, DecideNoDispatch},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := base
			tc.change(&f)
			if got := tierAssessment(f); got != tc.want {
				t.Fatalf("轻重档评估不符：%s != %s", got, tc.want)
			}
		})
	}
}

// TestTierCorrection 核对执行后校正只影响后续同类任务且规则有版本。
func TestTierCorrection(t *testing.T) {
	base := TierFacts{CorrectionOnlyFuture: true, CorrectionAuditVersion: true}
	cases := []struct {
		name   string
		change func(*TierFacts)
		want   TierDecision
	}{
		{"校正规则有版本且只影响后续", func(*TierFacts) {}, DecideCorrection},
		{"规则无版本不校正", func(f *TierFacts) {
			f.CorrectionAuditVersion = false
		}, DecideNoDispatch},
		{"校正反改在途分档", func(f *TierFacts) { f.RestageInFlight = true }, DecideNoDispatch},
		{"校正触发静默延长", func(f *TierFacts) { f.ExtendInFlight = true }, DecideNoDispatch},
		{"校正触发自动重跑", func(f *TierFacts) { f.AutoRerun = true }, DecideNoDispatch},
		{"校正影响在途任务", func(f *TierFacts) {
			f.CorrectionOnlyFuture = false
		}, DecideNoDispatch},
		{"零值事实不补造", func(f *TierFacts) { *f = TierFacts{} }, DecideNoDispatch},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := base
			tc.change(&f)
			if got := tierCorrection(f); got != tc.want {
				t.Fatalf("执行后校正结论不符：%s != %s", got, tc.want)
			}
		})
	}
}

// TestTierAssessmentRedLines 核对定档与压测验收的静态红线。
func TestTierAssessmentRedLines(t *testing.T) {
	code := schedulerCode(schedulerSource(t, "tier_assessment.go"))
	gates := schedulerSource(t, "../../docs/gate-pending.md")
	cases := []struct {
		name   string
		source string
		mark   string
		ban    bool
	}{
		{"最坏允许路径登记", code, "WorstAllowedPath", false},
		{"Harness 硬约束登记", code, "HarnessEnforceable", false},
		{"校正规则版本登记", code, "CorrectionAuditVersion", false},
		{"历史均值不替代尾部硬上限", code, "MeanOnlyEvidence", false},
		{"压测门槛未提级", gates, "容量／权重／等待阈值待真实压测冻结", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if strings.Contains(tc.source, tc.mark) == tc.ban {
				t.Fatalf("轻重档评估红线不符：%s / 禁止=%v", tc.mark, tc.ban)
			}
		})
	}
}
