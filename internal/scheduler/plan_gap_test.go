package scheduler

// 本文件用表驱动 t.Run 核对计划触发缺口与候选库边界（6.6）。
// 覆盖独立调度库／计划待办登记表／三类来源共用受理键只作评审缺口、
// EVENT 延期候选与 A08-R 跨宿主适配保持关闭、无新表与外部事件入口。
// 断言只证明开发线静态与隔离行为，不作联签、真实联验或生产放行证据。

import (
	"strings"
	"testing"
)

// TestPlanGapRegistration 核对缺口登记、门禁与契约目录的静态坐标。
func TestPlanGapRegistration(t *testing.T) {
	gates := schedulerSource(t, "../../docs/gate-pending.md")
	conflicts := schedulerSource(t, "../../docs/conflict-register.md")
	catalog := schedulerSource(t, "../../docs/contract-catalog.md")
	code := schedulerSource(t, "../task-coordinator/gates.go")
	cases := []struct {
		name   string
		source string
		mark   string
		ban    bool
	}{
		{"独立调度库缺口登记", gates, "计划触发缺口（独立调度库、计划／待办／任务来源登记表、三类来源共用受理键）", false},
		{"只作缺口登记不建表", gates, "只作评审缺口登记，不建表、不开放外部事件入口", false},
		{"9 项候选不注册路由", gates, "`generate_schedule_contract.py --check` 的 9 项候选不注册路由", false},
		{"计划门禁仍待决", gates, "`GATE_PENDING`", false},
		{"A07 不代替 A08 受理", gates, "A07 原键只读查证不代替 A08 受理", false},
		{"A08_R 候选开关", code, `CandidateA08R       CandidateID = "A08_R"`, false},
		{"不新增第 14 逻辑库", conflicts, "不新增第 14 逻辑库", false},
		{"D15 本期范围调整", conflicts, "不建表、不开放外部事件入口、不宣告启用或放行", false},
		{"EVENT 延期候选登记", catalog, "EVENT 延期候选，不纳入首期", false},
		{"A08-R 未联签不挂载", catalog, "跨宿主交接候选，A08-R 未联签不挂载", false},
		{"候选开关 A08_R 坐标", catalog, "`A08_R`", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if strings.Contains(tc.source, tc.mark) == tc.ban {
				t.Fatalf("计划缺口坐标不符：%s / 禁止=%v", tc.mark, tc.ban)
			}
		})
	}
}

// TestNoPlanTablesOrEventEntries 核对两库 schema 与外部事件入口边界。
func TestNoPlanTablesOrEventEntries(t *testing.T) {
	routes := schedulerSource(t, "../task-coordinator/http.go") +
		schedulerSource(t, "../task-coordinator/worker_http.go") +
		schedulerSource(t, "../../cmd/task-host/assemble.go")
	schema := schedulerSource(t, "../../database/task_runtime/schema.sql") +
		schedulerSource(t, "../../database/task_material/schema.sql")
	cases := []struct {
		name   string
		source string
		mark   string
	}{
		{"无外部事件入口", routes, "schedule-event-occurrences"},
		{"无跨宿主受理适配挂载", routes, "scheduled-task-acceptances"},
		{"无独立计划表", schema, "CREATE TABLE schedule_plans"},
		{"无计划待办登记表", schema, "CREATE TABLE schedule_todos"},
		{"无任务来源登记表", schema, "CREATE TABLE task_source_registry"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if strings.Contains(tc.source, tc.mark) {
				t.Fatalf("计划缺口被当作已落库或已挂载：%s", tc.mark)
			}
		})
	}
}
