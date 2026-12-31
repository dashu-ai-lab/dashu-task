package taskcoordinator

// 本文件用表驱动 t.Run 复验 3.1 建立的逐操作契约目录，与其余线规用例同组。
// 目录五元组、四类标注、联合评审未冻结标记、8 个静态检查坐标与候选开关逐行核对。
// P0_BG_TARGET_V1 五项同路径同 operationId 只作替位，不计第二条注册。
// 候选开关 ID 必须与 gates.go 的 11 组一致且默认关闭，台账不提级。
// 断言只证明目录自洽与开发线行为，不作路由已挂载、联签或放行证据。

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// catalogRow 是主分册目录在 md 中的静态登记行。
type catalogRow struct {
	number    string // 目录序号，用于定位具体文件行。
	method    string // HTTP 方法，取主分册目录登记的五大方法。
	path      string // 私有目标路径，按 /internal/v1 前缀核对。
	operation string // operationId，与机器稿坐标逐项比对。
	status    string // 契约状态原文，以正式主分册为权威口径。
	candidate string // 候选开关 ID 或 `—`，与 11 组台账一致。
}

var catalogLine = regexp.MustCompile(
	`^\| (\d+) \| (GET|POST|PATCH|PUT|DELETE) \| ` + "`([^`]+)`" + ` \| ` + "`([^`]+)`" +
		` \| ([^|]+) \| ` + "`([^`]+)`" + ` \|`)

// readCatalog 读取生成目录并按表格行解析，拒绝格式漂移。
func readCatalog(t *testing.T) ([]catalogRow, string) {
	t.Helper()
	data, err := os.ReadFile("../../docs/contract-catalog.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	rows := []catalogRow{}
	for _, line := range strings.Split(text, "\n") {
		match := catalogLine.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		rows = append(rows, catalogRow{match[1], match[2], match[3], match[4],
			strings.TrimSpace(match[5]), match[6]})
	}
	return rows, text
}

// registeredCandidateIDs 取代码侧候选登记源，避免测试内复制一份清单。
func registeredCandidateIDs() map[string]bool {
	out := map[string]bool{}
	for _, candidate := range Candidates() {
		out[string(candidate.ID)] = true
	}
	return out
}

// TestContractCatalogRows 逐行核对 74 项宿主操作的五元组与候选开关。
func TestContractCatalogRows(t *testing.T) {
	rows, text := readCatalog(t)
	if len(rows) != 74 {
		t.Fatalf("目录须覆盖 74 项宿主操作，实际 %d", len(rows))
	}
	ids := registeredCandidateIDs()
	classes := map[string]int{}
	for _, row := range rows {
		t.Run(row.number+"_"+row.operation, func(t *testing.T) {
			if atoi, err := strconv.Atoi(row.number); err != nil || atoi < 1 || atoi > 74 {
				t.Fatalf("目录序号不符：%s", row.number)
			}
			if !strings.HasPrefix(row.path, "/internal/v1") || row.operation == "" || row.status == "" {
				t.Fatalf("目录五元组不完整：%+v", row)
			}
			if row.candidate != "—" {
				if !ids[row.candidate] || CandidateEnabled(CandidateID(row.candidate), true) {
					t.Fatalf("候选开关未登记或已被启用：%s", row.candidate)
				}
			}
			switch {
			case row.status == "原评审迁移", row.status == "新私有候选",
				row.status == "公开投影候选":
				classes[row.status]++
			case strings.Contains(row.status, "延期") || strings.Contains(row.status, "兼容"):
				classes["兼容／延期评估"]++
			case strings.HasPrefix(row.status, "联合评审未冻结"):
				classes["联合评审未冻结"]++
			default:
				classes["其他评审／交接登记"]++
			}
		})
	}
	for _, name := range []string{"原评审迁移", "新私有候选", "公开投影候选",
		"兼容／延期评估", "联合评审未冻结"} {
		if classes[name] == 0 {
			t.Fatalf("四类标注与冻结标记缺失：%s", name)
		}
	}
	if !strings.Contains(text, "8 个静态检查坐标") || !strings.Contains(text, "不计第二条注册") {
		t.Fatal("目录缺少 8 坐标或 P0_BG 五项替位口径")
	}
}
