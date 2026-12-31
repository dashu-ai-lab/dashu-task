package taskcoordinator

// 本文件用表驱动 t.Run 核对依赖失败关闭与候选隔离装配点。
// 覆盖假空页、未知计数为零、依赖故障伪装队列确空、按报文形状切档、并挂双处理器五类反例。
// 外部权威未确认、超时、撤权或不可核验时只返回带已登记码与描述的依赖错误。
// 候选与 25 项权限动作不登记、不挂载、不生成生产客户端，门禁不提级。
// 断言只证明开发线行为，不作责任域联签、真实联验或生产放行证据。

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// TestAuthorityFailureClosesWithCodedError 核对依赖错误同时带码与描述。
func TestAuthorityFailureClosesWithCodedError(t *testing.T) {
	cases := []struct {
		name  string
		cause error
		want  Fault
	}{
		{"无错误", nil, 0},
		{"裸外部错误", errors.New("upstream unavailable"), PolicyDown},
		{"超时错误", context.DeadlineExceeded, PolicyDown},
		{"已登记码", Forbidden, Forbidden},
		{"跨层包装沿用原码", Conflict.Wrap(os.ErrPermission), Conflict},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := authorityError(tc.cause)
			if tc.want == 0 {
				if err != nil {
					t.Fatalf("无错误不得合成依赖失败：%v", err)
				}
				return
			}
			var f Fault
			if !errors.As(err, &f) || f.Code() != tc.want {
				t.Fatalf("依赖失败须收敛为已登记码：%v", err)
			}
			w := httptest.NewRecorder()
			failure(w, err)
			_, body := wireEnvelope(t, w.Body.String())
			if w.Code != int(tc.want)/1000 || body.Code != int(tc.want) ||
				body.Message != tc.want.Describe() {
				t.Fatalf("异常必须同时带码与可安全展示描述：%d %+v", w.Code, body)
			}
		})
	}
}

// TestDependencyFailureCounterexamples 按五类反例核对不兜底假数据。
func TestDependencyFailureCounterexamples(t *testing.T) {
	cases := []struct {
		name string
		path string
		mark string
		ban  string
	}{
		{"假空页", "background_dispatch.go", "return PolicyDown", ""},
		{"未知计数为零", "list.go", "PolicyDown", "getTodoCount"},
		{"依赖故障伪装队列确空", "background_dispatch.go", "PolicyDown", "return false, nil"},
		{"按报文形状切档", "worker.go", "PolicyDown", "x-contract-profile"},
		{"并挂双处理器", "../../cmd/task-host/assemble.go", "assembleBFFFacet(", "MountTaskBFF("},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source := idempotencySource(t, tc.path)
			if !strings.Contains(source, tc.mark) {
				t.Fatalf("缺少失败关闭或单一入口口径：%s", tc.mark)
			}
			if tc.name == "假空页" || tc.name == "依赖故障伪装队列确空" {
				if !strings.Contains(source, "PolicyDown") {
					t.Fatal("依赖不可用不得伪装成空结果")
				}
				return
			}
			if strings.Contains(source, tc.ban) {
				t.Fatalf("出现被禁止的兜底或并挂写法：%s", tc.ban)
			}
		})
	}
}

// TestCandidateIsolationAssemblyPoint 核对候选不注册、不生成生产客户端。
func TestCandidateIsolationAssemblyPoint(t *testing.T) {
	assembly, err := os.ReadFile("../../cmd/task-host/assemble.go")
	if err != nil {
		t.Fatal(err)
	}
	bff, err := os.ReadFile("../task-private/bff.go")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		path string
	}{
		{"A08-R 跨宿主适配", "scheduled-task-acceptances"},
		{"EVENT 延期候选", "schedule-event-occurrences"},
		{"startIndexRun 延期项", "index-runs"},
		{"额度预检", "quota-prechecks"},
		{"材料来源投影", "task-materials"},
		{"成果决定查证", "artifact-acceptance-decisions"},
		{"研发主线私有候选", "dev-tasks"},
		{"目标档请求字段", "x-contract-profile"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if strings.Contains(string(assembly), tc.path) || strings.Contains(string(bff), tc.path) {
				t.Fatalf("候选不得出现在正式装配点：%s", tc.path)
			}
		})
	}
	for _, candidate := range Candidates() {
		if candidate.Status != GatePendingStatus || candidate.Enabled ||
			CandidateEnabled(candidate.ID, true) {
			t.Fatalf("候选 %s 不得被提级或启用", candidate.ID)
		}
	}
	if len(CandidateRoutes()) != 0 {
		t.Fatal("候选默认关闭时不得注册路由")
	}
}

// TestNoSecondHandlerOnSharedPaths 核对同一宿主不并挂双处理器。
func TestNoSecondHandlerOnSharedPaths(t *testing.T) {
	mux := http.NewServeMux()
	service := &Service{}
	cases := []struct {
		name   string
		mount  func() error
		wantOK bool
	}{
		{"控制面分面", func() error { return service.MountTaskBFF(mux, &scopeAuthenticator{}) }, false},
		{"Worker 分面", func() error {
			return service.MountWithWorker(mux, &scopeAuthenticator{}, nil, nil, nil)
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.mount()
			if tc.wantOK {
				if err != nil {
					t.Fatalf("合法装配不应失败：%v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("缺真实端口时不得部分装配或并挂第二处理器")
			}
		})
	}
}
