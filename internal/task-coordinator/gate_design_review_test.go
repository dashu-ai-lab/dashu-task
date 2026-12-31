package taskcoordinator

// 本文件用表驱动 t.Run 核对 8.3 设计侧判据与 11 组门禁状态不提级。
// 覆盖逐项状态／差异／责任域、5 行待决契约送审签认单、
// API 主分册 §4 联合验收读法与对端缺件阻塞登记。
// 静态核对不写成责任域联签、契约冻结、真实联验或生产放行证据。

import (
	"strings"
	"testing"
)

// TestGateDesignReview 核对设计侧判据逐项登记且候选仍默认关闭。
func TestGateDesignReview(t *testing.T) {
	ledger := idempotencySource(t, "../../docs/gate-pending.md")
	start := strings.Index(ledger, "## 设计侧判据核对（8.3")
	if start < 0 {
		t.Fatal("缺少 8.3 设计侧判据核对章节")
	}
	section := ledger[start:]
	if next := strings.Index(section, "\n## "); next >= 0 {
		section = section[:next]
	}
	gates := []string{
		"A08_R", "SCHEDULE_ACTIONS_8", "A0_COVERAGE", "C02_WINDOW", "A14_FREEZE",
		"MATERIAL_PROJECTION", "QUOTA_PRECHECK", "A14_ACTION_1",
		"METERING_HANDOFF_11", "WORKER_TARGET_V1", "WORKFLOW_DEBUG_5",
	}
	cases := []struct {
		name string
		mark string
	}{
		{"逐项状态与差异", "逐项状态"},
		{"责任域列", "责任域"},
		{"状态全部沿用", "状态列全部沿用 `GATE_PENDING`，无条目被提级或勾选"},
		{"送审签认单", "ERR-01"},
		{"签认单五组", "AUD-05"},
		{"主分册联合验收", "API 主分册 §4 联合验收"},
		{"目录投影专项读法", "目录通过／投影通过／专项通过均非冻结或现场验收"},
		{"五类验收域", "五类验收域"},
		{"对端缺件阻塞", "dashu-workflow-engine/openapi.workflow-engine.v1.yaml"},
		{"不作放行证据", "不作责任域联签、契约冻结、真实联验或生产放行证据"},
	}
	for _, id := range gates {
		cases = append(cases, struct {
			name string
			mark string
		}{"门禁组 " + id, "| `" + id + "` | `GATE_PENDING` |"})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(section, tc.mark) {
				t.Fatalf("设计侧判据核对缺失：%s", tc.mark)
			}
		})
	}
	banned := []string{"`GATE_APPROVED`", "已解除门禁", "已勾选完成", "[x]"}
	for _, mark := range banned {
		t.Run("不提级 "+mark, func(t *testing.T) {
			if strings.Contains(section, mark) {
				t.Fatalf("设计侧核对不得提级或勾选：%s", mark)
			}
		})
	}
	if len(CandidateRoutes()) != 0 || CandidateEnabled(CandidateA08R, true) {
		t.Fatal("候选仍须默认关闭且无候选路由")
	}
}
