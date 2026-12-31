package taskcoordinator

// 本文件用表驱动 t.Run 核对三字段信封、真实 HTTP 状态、已登记六位码与公共头。
// 覆盖 http.Error、纯文本正文、自行编号、只有码值无描述、202 展示为执行完成五类反例。
// 405 按协议层例外无正文、必带 Allow；201/202 的 Location 由集中函数保证。
// 断言只证明开发线传输层行为，不作联签、真实联验或生产放行证据。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
)

// wireMux 构造只有 GET 的私有路由，用于核对 405 协议层例外与公共头。
func wireMux() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /internal/v1/tasks", func(w http.ResponseWriter, _ *http.Request) {
		success(w, http.StatusOK, map[string]string{"task_id": "wire-task"})
	})
	return PublicWire(mux)
}

// wireEnvelope 严格解码三字段信封，拒绝多余或缺失字段。
func wireEnvelope(t *testing.T, body string) (map[string]json.RawMessage, envelope) {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &fields); err != nil || len(fields) != 3 {
		t.Fatalf("应答必须是三字段信封：%s", body)
	}
	for _, key := range []string{"code", "message", "data"} {
		if _, ok := fields[key]; !ok {
			t.Fatalf("信封缺少字段 %s：%s", key, body)
		}
	}
	var out envelope
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("信封字段类型不符：%v", err)
	}
	return fields, out
}

// TestRegisteredCodesAreRealHTTPStatuses 核对 floor(code/1000)==HTTP 与公共头。
func TestRegisteredCodesAreRealHTTPStatuses(t *testing.T) {
	for code, message := range faultDescriptions {
		t.Run(strconv.Itoa(int(code)), func(t *testing.T) {
			w := httptest.NewRecorder()
			failure(w, code)
			if w.Code != int(code)/1000 {
				t.Fatalf("真实 HTTP 状态不符：%d", w.Code)
			}
			if w.Header().Get("Content-Type") != "application/json" ||
				w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("公共头缺失：%v", w.Header())
			}
			if w.Code == http.StatusUnauthorized && w.Header().Get("WWW-Authenticate") != "Bearer" {
				t.Fatal("401 必须带 Bearer 挑战头")
			}
			_, body := wireEnvelope(t, w.Body.String())
			if body.Code != int(code) || body.Message != message || body.Message == "" || body.Data != nil {
				t.Fatalf("异常必须同时带码与可安全展示描述：%+v", body)
			}
		})
	}
}

// TestWireRejectsDegradedEnvelopes 按五类反例核对传输层不降级为裸状态或明文。
func TestWireRejectsDegradedEnvelopes(t *testing.T) {
	cases := []struct {
		name  string
		check func(*testing.T)
	}{
		{"http.Error 明文反例", func(t *testing.T) {
			source, err := os.ReadFile("http.go")
			if err != nil {
				t.Fatal(err)
			}
			wire, err := os.ReadFile("wire.go")
			if err != nil {
				t.Fatal(err)
			}
			plain := "http.Error("
			if strings.Contains(string(source), plain) || strings.Contains(string(wire), plain) {
				t.Fatal("传输层不得用 http.Error 降级为明文")
			}
			w := httptest.NewRecorder()
			failure(w, Forbidden)
			wireEnvelope(t, w.Body.String())
		}},
		{"纯文本正文反例", func(t *testing.T) {
			w := httptest.NewRecorder()
			wireMux().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/internal/v1/tasks", nil))
			if w.Code != http.StatusMethodNotAllowed || w.Body.Len() != 0 {
				t.Fatalf("405 必须无正文：%d %q", w.Code, w.Body.String())
			}
			if strings.Contains(w.Header().Get("Content-Type"), "text/plain") {
				t.Fatal("405 不得声明纯文本正文")
			}
		}},
		{"自行编号反例", func(t *testing.T) {
			w := httptest.NewRecorder()
			failure(w, Fault(999999))
			if w.Code != int(Internal)/1000 {
				t.Fatalf("未登记编号必须收敛为已登记码：%d", w.Code)
			}
			_, body := wireEnvelope(t, w.Body.String())
			if body.Code != int(Internal) || body.Message != Internal.Describe() {
				t.Fatalf("自行编号不得进入正文：%+v", body)
			}
		}},
		{"只有码值无描述反例", func(t *testing.T) {
			w := httptest.NewRecorder()
			failure(w, Conflict.Wrap(os.ErrPermission))
			_, body := wireEnvelope(t, w.Body.String())
			cause := "permission denied"
			if body.Message == "" || body.Message == strconv.Itoa(body.Code) ||
				body.Message != Conflict.Describe() || strings.Contains(w.Body.String(), cause) {
				t.Fatalf("必须同时带码与安全描述，原因链不进正文：%+v", body)
			}
		}},
		{"202 当作执行完成反例", func(t *testing.T) {
			v := Accepted{Operation: "op-1", Status: "ACCEPTED", Task: "task-1"}
			w := httptest.NewRecorder()
			accepted(w, "/internal/v1/task-operations/"+v.Operation, v)
			if w.Code != http.StatusAccepted || v.Status == "SUCCEEDED" ||
				w.Header().Get("Location") != "/internal/v1/task-operations/"+v.Operation {
				t.Fatalf("202 只表示持久受理并给出权威查询入口：%d %v", w.Code, w.Header())
			}
			_, body := wireEnvelope(t, w.Body.String())
			if body.Code != 0 || body.Message != "success" {
				t.Fatalf("受理回执信封错误：%+v", body)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, tc.check)
	}
}

// TestPublicWireHeaders 核对每入口唯一请求号、no-store 与 405 的 Allow。
func TestPublicWireHeaders(t *testing.T) {
	cases := []struct {
		name    string
		method  string
		headers []string
	}{
		{"合法请求号沿用", http.MethodGet, []string{"req-0001"}},
		{"缺请求号生成", http.MethodGet, nil},
		{"重复请求号重建", http.MethodGet, []string{"req-a", "req-b"}},
		{"405 协议层例外", http.MethodPost, []string{"req-405"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, "/internal/v1/tasks", nil)
			for _, value := range tc.headers {
				r.Header.Add("X-Request-ID", value)
			}
			w := httptest.NewRecorder()
			wireMux().ServeHTTP(w, r)
			rid := w.Header().Get("X-Request-ID")
			if rid == "" || !id(rid) || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("每入口须有唯一请求号与 no-store：%v", w.Header())
			}
			if len(tc.headers) == 1 && rid != tc.headers[0] {
				t.Fatalf("合法请求号须沿用：%s != %s", rid, tc.headers[0])
			}
			if len(tc.headers) > 1 {
				for _, value := range tc.headers {
					if rid == value {
						t.Fatalf("重复请求号须重建唯一值：%s", rid)
					}
				}
			}
			if tc.method == http.MethodPost {
				allowed := w.Header().Get("Allow")
				if w.Code != http.StatusMethodNotAllowed || allowed == "" || w.Body.Len() != 0 {
					t.Fatalf("405 必带 Allow 且无正文：%d %v", w.Code, w.Header())
				}
				return
			}
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"code":0`) {
				t.Fatalf("业务响应仍是三字段信封：%d %s", w.Code, w.Body.String())
			}
		})
	}
}

// TestCreatedAcceptedCarryLocation 核对 201/202 的 Location 与缺地址失败关闭。
func TestCreatedAcceptedCarryLocation(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		location string
		write    func(http.ResponseWriter, string, any)
	}{
		{"201 持久对象", http.StatusCreated, "/internal/v1/tasks/task-1/claims/claim-1", created},
		{"202 受理操作", http.StatusAccepted, "/internal/v1/task-operations/op-1", accepted},
		{"201 缺 Location", int(Internal) / 1000, "", created},
		{"202 缺 Location", int(Internal) / 1000, "", accepted},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			tc.write(w, tc.location, nil)
			if w.Code != tc.status || w.Header().Get("Location") != tc.location ||
				w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("状态与公共头不符：%d %v", w.Code, w.Header())
			}
			_, body := wireEnvelope(t, w.Body.String())
			if tc.location == "" && body.Code != int(Internal) {
				t.Fatalf("缺 Location 须带已登记码失败关闭：%+v", body)
			}
		})
	}
}
