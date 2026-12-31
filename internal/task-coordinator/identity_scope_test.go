package taskcoordinator

// 本文件用表驱动 t.Run 核对可信身份作用域、宿主受众与领域动作分域。
// 覆盖请求自报身份、缺 action 旧报文、本机领取凭据用于 Worker 主动领取、
// DEBUG 受众读 RELEASE 输入四类反例；不补造字段、不跨档回落。
// DEBUG/RELEASE 输入受众只作联评设计值的静态分域登记，不作运行时登记。
// 断言只证明开发线行为，不作责任域联签、真实联验或生产放行证据。

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// scopeAuthenticator 记录入口凭据并返回固定的已验真主体或拒绝错误。
type scopeAuthenticator struct {
	principal Principal   // 预置的已验真主体，用于核对可信作用域提取。
	err       error       // 预置的拒绝错误，用于核对失败关闭分支。
	seen      Credentials // 入口实际收到的凭据，用于核对自报字段未进入权威。
}

func (a *scopeAuthenticator) Authenticate(_ context.Context, c Credentials) (Principal, error) {
	a.seen = c
	return a.principal, a.err
}

// scopeEndpoint 构造一条 BFF 宿主入口，业务处理器只回三字段成功信封。
func scopeEndpoint(a Authenticator, audience string) http.Handler {
	return endpoint(a, audience, func(w http.ResponseWriter, _ *http.Request, _ Principal) error {
		success(w, http.StatusOK, nil)
		return nil
	})
}

// scopeRequest 构造带合法凭据的请求，用于核对入口是否把自报字段当作授权事实。
func scopeRequest(url string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, url, nil)
	r.Header.Set("Authorization", "Bearer "+strings.Repeat("a", 43))
	r.Header.Set("X-Task-Delegation", "delegation-1")
	return r
}

// scopePrincipal 是已验真身份链提取的五维基准值。
func scopePrincipal() Principal {
	return Principal{Tenant: "tenant-1", Environment: "env-1", Employee: "employee-1",
		Device: "device-1", Lane: "lane-1"}
}

// TestTrustedScopeFromVerifiedIdentity 核对五维作用域只来自已验真主体。
func TestTrustedScopeFromVerifiedIdentity(t *testing.T) {
	cases := []struct {
		name      string
		principal Principal
		wantErr   error
	}{
		{"完整可信身份链", scopePrincipal(), nil},
		{"零值主体", Principal{}, Unauthorized},
		{"缺泳道", Principal{Tenant: "tenant-1", Environment: "env-1", Employee: "employee-1",
			Device: "device-1"}, Unauthorized},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scope, err := trustedScope(tc.principal)
			if err != tc.wantErr {
				t.Fatalf("作用域提取结果不符：%v", err)
			}
			if tc.wantErr != nil {
				if scope != (TrustedScope{}) {
					t.Fatalf("失败关闭时不得返回部分作用域：%+v", scope)
				}
				return
			}
			want := TrustedScope{"tenant-1", "env-1", "employee-1", "device-1", "lane-1"}
			if scope != want {
				t.Fatalf("作用域须逐维取自可信身份链：%+v", scope)
			}
		})
	}
}

// TestEndpointRejectsSelfReportedIdentity 覆盖自报身份与 action 旧报文两类反例。
func TestEndpointRejectsSelfReportedIdentity(t *testing.T) {
	cases := []struct {
		name   string
		url    string
		header string
	}{
		{"自报租户", "/internal/v1/tasks", "tenant_id"},
		{"自报员工", "/internal/v1/tasks", "employee_id"},
		{"自报设备", "/internal/v1/tasks", "device_thumbprint"},
		{"自报泳道", "/internal/v1/tasks", "lane_key"},
		{"自报受众", "/internal/v1/tasks", "audience"},
		{"action 旧报文", "/internal/v1/tasks", "action"},
		{"查询参数自报租户", "/internal/v1/tasks?tenant_id=other", ""},
		{"查询参数 action 旧报文", "/internal/v1/tasks?action=task.create", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := &scopeAuthenticator{principal: scopePrincipal()}
			r := scopeRequest(tc.url)
			if tc.header != "" {
				r.Header.Set(tc.header, "self-reported-value")
			}
			w := httptest.NewRecorder()
			scopeEndpoint(a, taskBFFAudience).ServeHTTP(w, r)
			_, body := wireEnvelope(t, w.Body.String())
			if w.Code != int(Unauthorized)/1000 || body.Code != int(Unauthorized) ||
				body.Message != Unauthorized.Describe() {
				t.Fatalf("自报字段必须带已登记码拒绝：%d %+v", w.Code, body)
			}
			if strings.Contains(w.Body.String(), "self-reported-value") || a.seen.Bearer != "" {
				t.Fatal("不得把自报值写入正文或继续调用权威")
			}
		})
	}
}

// TestAudiencePhaseDomains 核对 CONFIRM/EXECUTE 与宿主受众同时核验。
func TestAudiencePhaseDomains(t *testing.T) {
	cases := []struct {
		name     string
		audience string
		phase    string
		wantErr  error
	}{
		{"CONFIRM 阶段", audienceRuntimeRead, phaseConfirm, nil},
		{"EXECUTE 阶段", audienceRuntimeRead, phaseExecute, nil},
		{"本机恢复受众越界", audienceTaskRecovery, phaseExecute, Unauthorized},
		{"BFF 受众越界", taskBFFAudience, phaseConfirm, Unauthorized},
		{"未知阶段", audienceRuntimeRead, "LATEST", Invalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := verifyAudiencePhase(tc.audience, tc.phase); err != tc.wantErr {
				t.Fatalf("受众与阶段配对结果不符：%v", err)
			}
		})
	}
}

// TestInputPurposeDomains 核对 DEBUG/RELEASE 输入受众不互用、不跨档回落。
func TestInputPurposeDomains(t *testing.T) {
	cases := []struct {
		name      string
		audience  string
		operation string
		wantErr   error
	}{
		{"DEBUG 读 DEBUG 输入", audienceInputDebug, operationDebugInputs, nil},
		{"RELEASE 读 RELEASE 输入", audienceInputRelease, operationReleaseInput, nil},
		{"DEBUG 读 RELEASE 输入", audienceInputDebug, operationReleaseInput, Unauthorized},
		{"RELEASE 读 DEBUG 输入", audienceInputRelease, operationDebugInputs, Unauthorized},
		{"未登记输入受众", taskBFFAudience, operationReleaseInput, Unauthorized},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := verifyInputPurpose(tc.audience, tc.operation); err != tc.wantErr {
				t.Fatalf("输入受众与操作配对结果不符：%v", err)
			}
		})
	}
	// 设计值受众后缀与用途一致，但不作运行时受众登记。
	if !strings.HasSuffix(audienceInputDebug, purposeDebug) ||
		!strings.HasSuffix(audienceInputRelease, purposeRelease) {
		t.Fatal("联评设计值受众与用途不符")
	}
}

// TestWorkerCredentialNotReusedByBFF 核对本机领取凭据不用于 Worker 主动领取。
func TestWorkerCredentialNotReusedByBFF(t *testing.T) {
	cases := []struct {
		name     string
		audience string
	}{
		{"BFF 受众", taskBFFAudience},
		{"本机恢复受众", audienceTaskRecovery},
		{"运行读取受众", audienceRuntimeRead},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Credentials{Bearer: "worker-bearer", Delegation: "worker-delegation",
				Audience: workerRuntimeAudience}
			// 缺权威时失败关闭，权威在位时按受众不匹配拒绝，两种情况都不受理。
			if _, err := (&IdentityVerifier{}).Authenticate(context.Background(), c); err != PolicyDown {
				t.Fatalf("缺权威须失败关闭：%v", err)
			}
			verifier := &IdentityVerifier{client: &http.Client{}}
			if _, err := verifier.Authenticate(context.Background(), c); err != Unauthorized {
				t.Fatalf("Worker 凭据不得由本机 Verifier 受理：%v", err)
			}
			if tc.audience == workerRuntimeAudience {
				t.Fatal("Worker 受众不得与 BFF 分面共用")
			}
		})
	}
}
