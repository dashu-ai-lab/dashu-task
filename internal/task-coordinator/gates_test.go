package taskcoordinator

// 本文件用表驱动 t.Run 核对候选台账的默认关闭行为。
// 覆盖逐项状态、显式启用请求、未知标识、台账同步与候选入口四类边界。
// 断言只证明代码侧登记一致，不代表门禁已解除或已联签。
// 台账路径相对本包目录解析，不依赖执行时的绝对工作目录。
// 任何失败都按配置缺陷处理，不降级为警告或跳过。

import (
	"os"
	"strings"
	"testing"
)

// ledgerText 读取开发线门禁台账，缺文件按配置缺陷直接失败。
func ledgerText(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("../../docs/gate-pending.md")
	if err != nil {
		t.Fatalf("门禁台账不可读：%v", err)
	}
	return string(data)
}

// TestCandidateRegistryDefaultClosed 核对台账与代码清单一致且候选默认关闭。
func TestCandidateRegistryDefaultClosed(t *testing.T) {
	// 登记表为空或组数不符属于配置缺陷，先阻断后续逐项断言。
	registered := Candidates()
	if len(registered) != gateGroupCount {
		t.Fatalf("门禁组数应为 %d 组，实际 %d 组", gateGroupCount, len(registered))
	}
	// 表驱动核对每个候选的状态与默认关闭行为。
	for _, candidate := range registered {
		t.Run(string(candidate.ID), func(t *testing.T) {
			// 状态被提级即视为越权，不以测试结论替代责任域签认。
			if candidate.Status != GatePendingStatus {
				t.Fatalf("候选 %s 状态被提级为 %s", candidate.ID, candidate.Status)
			}
			// 登记表不允许出现默认启用的条目。
			if candidate.Enabled {
				t.Fatalf("候选 %s 默认不得启用", candidate.ID)
			}
			// 常规判定与显式启用请求都必须返回关闭。
			if CandidateEnabled(candidate.ID, false) || CandidateEnabled(candidate.ID, true) {
				t.Fatalf("候选 %s 显式启用请求不得改变默认关闭", candidate.ID)
			}
		})
	}
}

// TestCandidateRoutesEmpty 核对无候选路由注册，且未知标识不会放通。
func TestCandidateRoutesEmpty(t *testing.T) {
	// 路由为空与未知标识失败关闭共同构成候选默认阻断。
	if routes := CandidateRoutes(); len(routes) != 0 {
		t.Fatalf("候选默认关闭时不应注册入口：%s", strings.Join(routes, ","))
	}
	// 未登记标识即使携带显式启用请求也必须失败关闭。
	if CandidateEnabled("UNREGISTERED_CANDIDATE", true) {
		t.Fatal("未登记候选不得被显式启用请求放通")
	}
	// 副本修改不得影响登记表，防止调用方绕过默认关闭。
	copied := Candidates()
	copied[0].Enabled = true
	if CandidateEnabled(copied[0].ID, true) {
		t.Fatal("登记表返回副本被修改后不应影响默认关闭状态")
	}
}

// TestGateLedgerSynchronized 核对台账与代码清单标识一致且无条目被提级。
func TestGateLedgerSynchronized(t *testing.T) {
	ledger := ledgerText(t)
	// 台账须有 11 组、25 项权限动作与候选开关清单口径。
	for _, expected := range []string{
		"11 组 GATE_PENDING", "25 项权限动作", "候选开关清单",
		"移交 ≠ 解除 ≠ 启用", "GATE_PENDING",
	} {
		t.Run(expected, func(t *testing.T) {
			if !strings.Contains(ledger, expected) {
				t.Fatalf("台账缺少口径 %q", expected)
			}
		})
	}
	// 台账不得出现已勾选、已解除或已签认的提级表述。
	for _, forbidden := range []string{"- [x]", "已解除", "已签认", "已放行"} {
		t.Run("禁止"+forbidden, func(t *testing.T) {
			if strings.Contains(ledger, forbidden) {
				t.Fatalf("台账出现提级表述 %q", forbidden)
			}
		})
	}
	// 每个代码侧候选标识都要能在台账找到同名条目。
	for _, candidate := range Candidates() {
		t.Run("同步"+string(candidate.ID), func(t *testing.T) {
			if !strings.Contains(ledger, string(candidate.ID)) {
				t.Fatalf("台账缺少候选 %s", candidate.ID)
			}
		})
	}
}

// TestFormalRoutesHaveNoCandidatePaths 只读断言正式路由表无候选路径。
func TestFormalRoutesHaveNoCandidatePaths(t *testing.T) {
	data, err := os.ReadFile("http.go")
	if err != nil {
		t.Fatalf("正式路由表不可读：%v", err)
	}
	routes := string(data)
	// 候选路径逐项表驱动，任一出现即视为越权注册。
	for _, candidatePath := range []string{
		"artifact-acceptance-decisions", "task-materials", "quota-prechecks",
		"scheduled-task-acceptances", "startIndexRun", "recordScheduleEvent",
	} {
		t.Run(candidatePath, func(t *testing.T) {
			if strings.Contains(routes, candidatePath) {
				t.Fatalf("正式路由表不得注册候选路径 %s", candidatePath)
			}
		})
	}
}
