package taskcoordinator

// 本文件用表驱动 t.Run 核对具名带码错误、可安全展示描述与原因链边界。
// 覆盖裸错误上抛、跨层包装沿用原码、未知编号收敛、原因链不进正文四类反例。
// 传输层只做取码映射，不自行编号、不从文案猜码、不引入第二套错误框架。
// 断言只证明开发线行为，不提级为联签、真实联验或生产放行证据。

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
)

// envelope 是平台三字段信封，用于核对异常返回的码与描述。
type envelope struct {
	Code    int    `json:"code"`    // 已登记六位码，同步错误满足 floor(code/1000)==HTTP。
	Message string `json:"message"` // 可安全展示的错误描述，不含原因链或敏感原文。
	Data    any    `json:"data"`    // 异常固定为 null，成功才携带业务正文。
}

// failureOf 走真实传输层取码映射并返回状态与三字段信封。
func failureOf(t *testing.T, err error) (int, envelope) {
	t.Helper()
	recorder := httptest.NewRecorder()
	failure(recorder, err)
	var body envelope
	if err := json.NewDecoder(recorder.Body).Decode(&body); err != nil {
		t.Fatalf("异常返回必须是三字段信封：%v", err)
	}
	return recorder.Code, body
}

// TestRegisteredFaultsCarryCodeAndDescription 核对登记表齐全且码与状态一致。
func TestRegisteredFaultsCarryCodeAndDescription(t *testing.T) {
	for code, message := range faultDescriptions {
		t.Run(strconv.Itoa(int(code)), func(t *testing.T) {
			if message == "" || code.Describe() != message {
				t.Fatalf("码 %d 缺少可安全展示描述", code)
			}
			if int(code)/1000 != int(code.Code())/1000 {
				t.Fatalf("码 %d 的 HTTP 状态不满足 floor(code/1000)", code)
			}
			text := code.Error()
			if !strings.Contains(text, strconv.Itoa(int(code))) || !strings.Contains(text, message) {
				t.Fatalf("错误文本须同时含码与描述：%s", text)
			}
			status, body := failureOf(t, code)
			if status != int(code)/1000 || body.Code != int(code) || body.Message != message {
				t.Fatalf("映射不符：状态 %d 信封 %+v", status, body)
			}
		})
	}
}

// TestFaultErrorBoundaries 核对四类带码错误边界反例按预期失败关闭。
func TestFaultErrorBoundaries(t *testing.T) {
	cases := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   Fault
		wantMsg    string
	}{
		{"裸错误上抛收敛为内部错误", errors.New("raw-layer-secret"), 500, Internal, "内部错误"},
		{"跨层包装沿用原码", Unauthorized.Wrap(errors.New("inner-secret")), 401, Unauthorized, "未认证"},
		{"未知编号收敛为已登记码", Fault(999999), 500, Internal, "内部错误"},
		{"未知编号包装仍收敛", Fault(999999).Wrap(errors.New("inner-secret")), 500, Internal, "内部错误"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, body := failureOf(t, tc.err)
			if status != tc.wantStatus || body.Code != int(tc.wantCode) || body.Message != tc.wantMsg {
				t.Fatalf("取码映射不符：状态 %d 信封 %+v", status, body)
			}
			// 原因链与上游敏感文本不得进入响应正文。
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			for _, secret := range []string{"raw-layer-secret", "inner-secret", "999999"} {
				if strings.Contains(string(raw), secret) {
					t.Fatalf("响应正文泄露原因链或未登记编号 %q", secret)
				}
			}
		})
	}
}

// TestFaultCausePreservesCodeAndChain 核对包装不改码且原因链仅供诊断。
func TestFaultCausePreservesCodeAndChain(t *testing.T) {
	cause := errors.New("upstream-detail")
	wrapped := Forbidden.Wrap(cause)
	t.Run("errors.As 取回原码", func(t *testing.T) {
		var fault Fault
		if !errors.As(wrapped, &fault) || fault != Forbidden {
			t.Fatal("跨层包装不得丢失已登记码")
		}
	})
	t.Run("Unwrap 保留原因链", func(t *testing.T) {
		if !errors.Is(wrapped, cause) {
			t.Fatal("原因链应可通过 Unwrap 定位")
		}
		if strings.Contains(wrapped.Error(), "upstream-detail") {
			t.Fatal("错误文本不得包含原因链")
		}
	})
	t.Run("WWW-Authenticate 按码映射", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		failure(recorder, Unauthorized.Wrap(cause))
		if recorder.Header().Get("WWW-Authenticate") != "Bearer" {
			t.Fatal("401 缺少 WWW-Authenticate")
		}
		if strings.Contains(recorder.Body.String(), "upstream-detail") {
			t.Fatal("原因链不得进入响应正文")
		}
	})
}

// TestNoSecondErrorFramework 核对不跨独立 Go module 导入其他服务错误框架。
func TestNoSecondErrorFramework(t *testing.T) {
	t.Run("不导入 specconst", func(t *testing.T) {
		for _, file := range []string{"model.go", "http.go", "identity_bff.go"} {
			body, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(body), "specconst") {
				t.Fatalf("%s 出现第二套错误框架", file)
			}
		}
	})
	t.Run("对端码比对使用已登记常量", func(t *testing.T) {
		body, err := os.ReadFile("identity_bff.go")
		if err != nil {
			t.Fatal(err)
		}
		text := executableCode(string(body))
		for _, literal := range []string{"*out.Code == 401001", "*out.Code == 403001"} {
			if strings.Contains(text, literal) {
				t.Fatalf("对端码比对仍使用散落码字面量 %q", literal)
			}
		}
	})
	t.Run("HTTP 状态与信封字段", func(t *testing.T) {
		_, body := failureOf(t, Forbidden)
		if body.Code != int(Forbidden) || body.Message != Forbidden.Describe() || body.Data != nil {
			t.Fatalf("异常信封不符：%+v", body)
		}
		if http.StatusForbidden != int(Forbidden)/1000 {
			t.Fatal("已登记码与真实 HTTP 状态不一致")
		}
	})
}

// executableCode 去掉整行注释，避免口径说明参与码字面量扫描。
func executableCode(body string) string {
	lines := make([]string, 0)
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}
