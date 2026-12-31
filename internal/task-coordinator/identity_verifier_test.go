package taskcoordinator

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestIdentityVerifier(t *testing.T) {
	peer, trust, _ := workerRuntimeTestCertificate(t)
	for _, tc := range []struct {
		name, tenant string
		status       int
		want         error
	}{
		{"live principal", "tenant", 200, nil},
		{"wrong tenant", "wrong", 200, PolicyDown},
		{"redirect", "tenant", 307, PolicyDown},
		{"denied", "tenant", 403, Forbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/internal/v1/identity/task-bff-credential-verifications" ||
					r.TLS == nil || len(r.TLS.VerifiedChains) == 0 {
					t.Error("错误的验证路由或未验证的客户端证书")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if tc.status == http.StatusTemporaryRedirect {
					w.Header().Set("Location", "/must-not-follow")
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				if tc.status == http.StatusForbidden {
					_, _ = w.Write([]byte(`{"code":403001,"message":"forbidden","data":null}`))
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "message": "success", "data": map[string]any{
					"session_id": "session", "employee_id": "employee", "tenant_id": tc.tenant,
					"environment_ref": "environment", "audience": taskBFFAudience,
					"device_thumbprint": strings.Repeat("A", 43), "access_expires_at": time.Now().Add(time.Minute),
				}})
			}))
			server.TLS = &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert,
				ClientCAs: trust}
			server.StartTLS()
			defer server.Close()
			roots := x509.NewCertPool()
			roots.AddCert(server.Certificate())
			verifier, err := NewIdentityVerifier(server.URL, "tenant", "environment", "lane", roots, peer)
			if err != nil {
				t.Fatal(err)
			}
			defer verifier.CloseIdleConnections()
			if _, ok := any(verifier).(TaskLoginOriginRegistrar); ok {
				t.Fatal("验证客户端不得暴露来源登记能力")
			}
			c := Credentials{Bearer: strings.Repeat("A", 43), Delegation: "fixture", Audience: taskBFFAudience}
			p, err := verifier.Authenticate(context.Background(), c)
			if err != tc.want || (err == nil && (p.Employee != "employee" || p.Lane != "lane")) {
				t.Fatalf("验证结果错误: %v，期望 %v", err, tc.want)
			}
		})
	}
}
