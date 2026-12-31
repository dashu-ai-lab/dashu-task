package taskcoordinator

// 本文件用表驱动 t.Run 核对受理回执与操作查询分离（4.3）。
// 覆盖完整可信 202 直读原 task_id、getTaskOperation 独立读权、未知查证顺序、
// 窗口未知保持未决，以及标准流程 201 + Flow 不走普通 startTask HTTP。
// 断言只证明开发线静态与隔离行为，不作联签、真实联验或生产放行证据。

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// acceptanceFixture 构造完整可信的 202 受理回执与操作权威查询入口。
func acceptanceFixture() (Accepted, string) {
	return Accepted{Operation: "operation-1", Status: statusQueued, Task: "task-1"},
		taskOperationLocation("operation-1")
}

// unknownFixture 构造窗口内的原键原报文查证坐标，不含任何写命令。
func unknownFixture() UnknownVerification {
	now := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	return UnknownVerification{
		Operation:           "operation-1",
		OperationAuthorized: true,
		Key:                 strings.Repeat("a", 16),
		Digest:              "sha256:" + strings.Repeat("a", 64),
		WindowKnown:         true,
		Now:                 now,
		Expires:             now.Add(time.Minute),
	}
}

// TestAcceptanceReadCoordinate 核对完整可信 202 只按原 task_id 直读。
func TestAcceptanceReadCoordinate(t *testing.T) {
	base, location := acceptanceFixture()
	cases := []struct {
		name     string
		change   func(*Accepted, *string)
		wantPath string
		wantErr  bool
	}{
		{"完整可信回执", func(*Accepted, *string) {}, pathTasks + "task-1", false},
		{"ACCEPTED 仍是持久受理", func(v *Accepted, _ *string) {
			v.Status = statusAccepted
		}, pathTasks + "task-1", false},
		{"写成 SUCCEEDED", func(v *Accepted, _ *string) { v.Status = "SUCCEEDED" }, "", true},
		{"写成 FAILED", func(v *Accepted, _ *string) { v.Status = "FAILED" }, "", true},
		{"写成 CANCELLED", func(v *Accepted, _ *string) { v.Status = "CANCELLED" }, "", true},
		{"受理状态未知", func(v *Accepted, _ *string) { v.Status = "RECONCILING" }, "", true},
		{"操作当任务", func(v *Accepted, _ *string) { v.Task = v.Operation }, "", true},
		{"缺 task_id", func(v *Accepted, _ *string) { v.Task = "" }, "", true},
		{"缺 operation_id", func(v *Accepted, _ *string) { v.Operation = "" }, "", true},
		{"Location 指向任务", func(_ *Accepted, l *string) { *l = pathTasks + "task-1" }, "", true},
		{"Location 为空", func(_ *Accepted, l *string) { *l = "" }, "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			receipt, loc := base, location
			tc.change(&receipt, &loc)
			got, err := acceptanceReadCoordinate(receipt, loc)
			if (err != nil) != tc.wantErr {
				t.Fatalf("完整可信回执判定不符：%v", err)
			}
			if got != tc.wantPath {
				t.Fatalf("直读坐标须按原 task_id：%s != %s", got, tc.wantPath)
			}
			if err == nil && (strings.Contains(got, receipt.Operation) || terminal(statusQueued)) {
				t.Fatal("202 不得按操作 ID 直读或写成执行终态")
			}
		})
	}
}

// TestAcceptedWireIsNotCompletion 核对 202 应答体不展示执行完成。
func TestAcceptedWireIsNotCompletion(t *testing.T) {
	receipt, location := acceptanceFixture()
	w := httptest.NewRecorder()
	accepted(w, location, receipt)
	if w.Code != http.StatusAccepted {
		t.Fatalf("受理应答状态不符：%d", w.Code)
	}
	if w.Header().Get("Location") != location {
		t.Fatal("Location 须指向操作权威查询入口")
	}
	body := w.Body.String()
	for _, mark := range []string{"SUCCEEDED", "FAILED", "CANCELLED"} {
		t.Run(mark+" 不进回执", func(t *testing.T) {
			if strings.Contains(body, mark) {
				t.Fatalf("202 不得展示执行终态：%s", mark)
			}
		})
	}
	if !strings.Contains(body, `"status":"QUEUED"`) ||
		!strings.Contains(body, `"task_id":"task-1"`) {
		t.Fatal("202 须携带原 task_id 与持久受理状态")
	}
}

// TestUnknownVerificationOrder 核对未知查证顺序与窗口未决口径。
func TestUnknownVerificationOrder(t *testing.T) {
	base := unknownFixture()
	cases := []struct {
		name   string
		change func(*UnknownVerification)
		want   VerificationStep
	}{
		{"获权原操作优先", func(*UnknownVerification) {}, StepOriginalOperation},
		{"获权原操作不因窗口届满降级", func(v *UnknownVerification) {
			v.Expires = v.Now
		}, StepOriginalOperation},
		{"无原操作窗口内按原键原报文", func(v *UnknownVerification) {
			v.Operation, v.OperationAuthorized = "", false
		}, StepOriginalKey},
		{"原操作未获权等同无可用操作", func(v *UnknownVerification) {
			v.OperationAuthorized = false
		}, StepOriginalKey},
		{"窗口未知保持未决", func(v *UnknownVerification) {
			v.Operation, v.OperationAuthorized, v.WindowKnown = "", false, false
		}, StepUndecided},
		{"窗口届满保持未决", func(v *UnknownVerification) {
			v.Operation, v.OperationAuthorized, v.Expires = "", false, v.Now
		}, StepUndecided},
		{"缺可信截止时刻", func(v *UnknownVerification) {
			v.Operation, v.OperationAuthorized, v.Expires = "", false, time.Time{}
		}, StepUndecided},
		{"换键不查证", func(v *UnknownVerification) {
			v.Operation, v.OperationAuthorized, v.Key = "", false, "short"
		}, StepUndecided},
		{"异参摘要不查证", func(v *UnknownVerification) {
			v.Operation, v.OperationAuthorized, v.Digest = "", false, "sha256:other"
		}, StepUndecided},
		{"空坐标不查证", func(v *UnknownVerification) {
			*v = UnknownVerification{}
		}, StepUndecided},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := base
			tc.change(&v)
			if got := unknownVerification(v); got != tc.want {
				t.Fatalf("未知查证顺序不符：%s != %s", got, tc.want)
			}
		})
	}
}

// TestStandardFlowLocationSeparation 核对 201 + Flow 只定位可读实例、不套用受理回执。
func TestStandardFlowLocationSeparation(t *testing.T) {
	cases := []struct {
		name     string
		instance string
		wantErr  bool
	}{
		{"已创建实例", "flow-1", false},
		{"缺实例标识", "", true},
		{"畸形实例标识", "flow id", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, location, err := flowCreation(tc.instance)
			if (err != nil) != tc.wantErr {
				t.Fatalf("流程实例定位判定不符：%v", err)
			}
			if err != nil {
				return
			}
			if status != http.StatusCreated || status == http.StatusAccepted {
				t.Fatalf("流程回执须为 201 已创建，不是 202 受理：%d", status)
			}
			// Flow 的 data 字段以正式分册为准；此处只核对 201 的可读对象定位。
			if location != pathFlowInstances+tc.instance ||
				strings.Contains(location, pathTaskOperations) {
				t.Fatalf("201 Location 须指向已创建的流程实例：%s", location)
			}
		})
	}
}

// TestAcceptanceReadRedLines 核对现有装配的独立读权、查证顺序与形状分离。
func TestAcceptanceReadRedLines(t *testing.T) {
	getOperation := functionBody(t, "service.go", "func (s *Service) GetOperation(")
	operationHTTP := functionBody(t, "http.go", "func (s *Service) operationHTTP(")
	startHTTP := functionBody(t, "http.go", "func (s *Service) startHTTP(")
	routes := functionBody(t, "http.go", "func (s *Service) mountTaskRoutes(")
	verify := functionBody(t, "acceptance_receipt.go", "func unknownVerification(")
	flow := functionBody(t, "acceptance_receipt.go", "func flowCreation(")
	cases := []struct {
		name   string
		source string
		mark   string
		ban    bool
	}{
		{"操作独立读权先验", getOperation, "actionOperationRead", false},
		{"任务读权再判", getOperation, "actionTaskRead", false},
		{"操作读权在读库之前",
			getOperation[:strings.Index(getOperation, "task_runtime.operations")],
			"actionOperationRead", false},
		{"操作查询不复用提交凭据", operationHTTP, "requestCredentials", true},
		{"操作查询不凭原键授读", operationHTTP, "Idempotency-Key", true},
		{"完整回执先核对再应答", startHTTP[:strings.Index(startHTTP, "accepted(")], "acceptanceReadCoordinate", false},
		{"Location 由集中函数生成", startHTTP, "taskOperationLocation", false},
		{"普通受理不挂流程入口", routes, "workflow-instances", true},
		{"未知优先查原操作", verify[:strings.Index(verify, "return StepOriginalKey")], "StepOriginalOperation", false},
		{"流程定位不套用 202 回执", flow, "accepted(", true},
		{"流程定位不调用普通提交入口", flow, "s.startHTTP", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if strings.Contains(tc.source, tc.mark) == tc.ban {
				t.Fatalf("受理回执红线不符：%s / 禁止=%v", tc.mark, tc.ban)
			}
		})
	}
	if !strings.Contains(idempotencySource(t, "wire.go"), "http.StatusAccepted") ||
		strings.Contains(flow, statusQueued) {
		t.Fatal("202 与 201 + Flow 形状须分离")
	}
}
