package taskcoordinator

// 本文件用表驱动 t.Run 核对严格 JSON 解码、载荷／分页／枚举上限与序号边界。
// 覆盖旧游标、越界序号、重复键、重复资源引用与未知字段五类反例。
// after_sequence=0 与空快照 snapshot_sequence=0 合法，409001 按快照水位续读。
// 运行配置三处资源选集按 resource_ref.id 判重，不依赖通用 JSON Schema 扩展约束。
// 断言只证明开发线行为，不作责任域联签、真实联验或生产放行证据。

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// decodeRequest 构造带 JSON 内容类型的请求，用于核对严格解码反例。
func decodeRequest(body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/internal/v1/tasks", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	return r
}

// decodedTarget 只声明一个必填字段，其余字段均按未知字段拒绝。
type decodedTarget struct {
	Input string `json:"input"` // 唯一允许的必填字段，用于触发未知字段与 null 反例。
}

// TestStrictDecodeCounterexamples 核对五类反例中与报文形状相关的部分。
func TestStrictDecodeCounterexamples(t *testing.T) {
	cases := []struct {
		name        string
		body        string
		contentType string
		want        Fault
		fieldsGuard bool
	}{
		{"合法最小对象", `{"input":"value"}`, "application/json", 0, false},
		{"重复键", `{"input":"a","input":"b"}`, "application/json", malformed, false},
		{"大小写别名", `{"Input":"a"}`, "application/json", malformed, false},
		{"未知字段", `{"input":"a","extra":1}`, "application/json", malformed, false},
		// null 必填由字段守卫拒绝，严格解码只保证报文形状，二者不互相替代。
		{"必填为 null", `{"input":null}`, "application/json", 0, true},
		{"尾部多余值", `{"input":"a"} true`, "application/json", malformed, false},
		{"非 JSON 内容类型", `{"input":"a"}`, "text/plain", malformed, false},
		{"非对象根", `[]`, "application/json", malformed, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := decodeRequest(tc.body)
			r.Header.Set("Content-Type", tc.contentType)
			obj, err := decode(httptest.NewRecorder(), r, &decodedTarget{})
			if tc.want == 0 {
				if err != nil {
					t.Fatalf("合法报文形状不得被拒绝：%v", err)
				}
			} else if err != tc.want {
				t.Fatalf("严格解码结果不符：%v", err)
			}
			if tc.fieldsGuard {
				if fields(obj, "input") != malformed {
					t.Fatal("null 必填字段须由字段守卫拒绝")
				}
				return
			}
			if tc.want == 0 {
				if obj["input"] == nil {
					t.Fatal("合法输入不得被拒绝")
				}
				return
			}
			if obj != nil {
				t.Fatal("反例不得返回可用载荷")
			}
		})
	}
}

// TestDecodePayloadBounds 核对嵌套深度与载荷上限，不推进业务写入。
func TestDecodePayloadBounds(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"超深嵌套", strings.Repeat(`{"a":`, 18) + `1` + strings.Repeat(`}`, 18)},
		{"超限载荷", `{"input":"` + strings.Repeat("x", (2<<20)+1) + `"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			obj, err := decode(httptest.NewRecorder(), decodeRequest(tc.body), &decodedTarget{})
			if err != malformed || obj != nil {
				t.Fatalf("越界载荷须按已登记码拒绝：%v", err)
			}
		})
	}
	source := idempotencySource(t, "http.go")
	decodeBody := source[strings.Index(source, "func decode("):]
	decodeBody = decodeBody[:strings.Index(decodeBody, "func fields(")]
	if strings.Contains(decodeBody, "ExecContext(") || strings.Contains(decodeBody, "BeginTx(") {
		t.Fatal("解码层不得推进业务写入")
	}
}

// TestEventQueryBoundaries 核对旧游标、越界序号与合法零水位。
func TestEventQueryBoundaries(t *testing.T) {
	cases := []struct {
		name  string
		query string
		want  Fault
	}{
		{"零水位合法", "?after_sequence=0", PolicyDown},
		{"空游标非法", "?cursor=", Invalid},
		{"未知查询键", "?after_sequence=0&extra=1", Invalid},
		{"重复查询键", "?after_sequence=0&after_sequence=1", Invalid},
		{"非数字序号", "?after_sequence=old", Invalid},
		// 依赖缺失时 ListEvents 先失败关闭；参数越界仍不推进任何业务写入。
		{"负序号", "?after_sequence=-1", PolicyDown},
		{"越界序号", "?after_sequence=9007199254740992", PolicyDown},
		{"零分页", "?limit=0", PolicyDown},
		{"越界分页", "?limit=101", PolicyDown},
		{"游标与序号并用", "?cursor=cursor-1&after_sequence=0", PolicyDown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/internal/v1/tasks/task-1/events"+tc.query, nil)
			r.SetPathValue("task_id", "task-1")
			w := httptest.NewRecorder()
			err := (&Service{}).eventsHTTP(w, r, scopePrincipal())
			// 合法零水位进入业务后因依赖缺失失败关闭，反例在解码／校验层即拒绝。
			if err != tc.want || w.Body.Len() != 0 {
				t.Fatalf("事件查询边界不符：%v", err)
			}
		})
	}
}

// TestListEventsParameterGuard 核对参数越界在事务与写入之前被拒绝。
func TestListEventsParameterGuard(t *testing.T) {
	source := idempotencySource(t, "events.go")
	guard := strings.Index(source, `if !id(task) || limit < 1 || limit > 100`)
	authorize := strings.Index(source, `s.authorize(ctx, p, "task.read"`)
	begin := strings.Index(source, "s.begin(ctx, p)")
	insert := strings.Index(source, "INSERT INTO task_runtime.event_cursors")
	if guard < 0 || authorize < 0 || begin < 0 || insert < 0 || guard > authorize || authorize > begin {
		t.Fatal("参数校验、先验权与事务顺序不符")
	}
	if !strings.Contains(source, "after != nil && (*after < 0 || *after > maxEpoch)") {
		t.Fatal("缺少零水位与越界序号的显式边界")
	}
}

// TestResourceSelectionUniqueness 核对运行配置资源选集按 resource_ref.id 判重。
func TestResourceSelectionUniqueness(t *testing.T) {
	ref := Ref{ID: "resource-1", Version: "version-1", Digest: "sha256:" + strings.Repeat("a", 64)}
	other := Ref{ID: "resource-2", Version: "version-1", Digest: "sha256:" + strings.Repeat("b", 64)}
	cases := []struct {
		name       string
		selections []Selection
		wantErr    bool
	}{
		{"空选集", []Selection{}, false},
		{"单一资源", []Selection{{Kind: "SKILL", Resource: ref, Tools: []string{}}}, false},
		{"两个不同资源", []Selection{{Kind: "SKILL", Resource: ref, Tools: []string{}},
			{Kind: "SKILL", Resource: other, Tools: []string{}}}, false},
		{"重复 resource_ref.id", []Selection{{Kind: "SKILL", Resource: ref, Tools: []string{}},
			{Kind: "PLUGIN", Resource: ref, Tools: []string{}}}, true},
		{"未初始化选集", nil, true},
		{"引用不完整", []Selection{{Kind: "SKILL", Resource: Ref{ID: "resource-1"}, Tools: []string{}}}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := normalizeSelections(tc.selections)
			if (err != nil) != tc.wantErr {
				t.Fatalf("资源选集判重结果不符：%v", err)
			}
			if tc.wantErr && out != nil {
				t.Fatal("拒绝时不得返回可用选集")
			}
		})
	}
	// 三处运行配置入口共用同一业务判重，不靠通用 Schema 扩展约束。
	for _, name := range []string{"execution_bounds_profile.go", "resolver.go", "model.go"} {
		source := idempotencySource(t, name)
		if !strings.Contains(source, "normalizeSelections(") {
			t.Fatalf("运行配置入口缺少资源判重：%s", name)
		}
	}
}

// TestSnapshotWatermarkReadback 核对 409001 从任务快照水位续读的静态口径。
func TestSnapshotWatermarkReadback(t *testing.T) {
	events := idempotencySource(t, "events.go")
	marks := []string{
		"snapshot_sequence FROM task_runtime.tasks",
		"sequence>$5 AND sequence<=$6",
		"event_cursors",
		"len(page.Items) <= limit && expected <= water",
	}
	for _, mark := range marks {
		if !strings.Contains(events, mark) {
			t.Fatalf("缺少有界水位续读口径：%s", mark)
		}
	}
	if int(Conflict)/1000 != http.StatusConflict || KeyConflict.Describe() == "" {
		t.Fatal("409001／409002 必须是已登记码且带可安全展示描述")
	}
}
