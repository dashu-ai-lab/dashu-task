package taskprivate

import (
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	tasks "github.com/dashu-ai-lab/dashu-task/internal/task-coordinator"
)

func TestBFFRequiresDependencies(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  BFFConfig
	}{
		{"empty", BFFConfig{}},
		{"configured peer only", BFFConfig{BFFPeer: &x509.Certificate{Raw: []byte("fixture")}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if h, err := NewBFF(tc.cfg, BFFDependencies{}); h != nil || !errors.Is(err, tasks.Invalid) {
				t.Fatalf("partial composition permitted: %v", err)
			}
		})
	}
}

// 这些端口只验证组合根装配，不会发起业务调用或数据库连接。
type assemblyPorts struct {
	tasks.Authenticator
	tasks.TaskLoginOriginRegistrar
	tasks.TaskEligibilitySource
	tasks.TaskMaterialSource
	tasks.RuntimeSource
	tasks.ClaimAuthority
	tasks.ResultAuthority
}

func TestBFFRequiresSeparateOriginPort(t *testing.T) {
	ports := &assemblyPorts{}
	authority := AuthorityHTTPS{Origin: "https://private.example", Roots: x509.NewCertPool()}
	cfg := BFFConfig{Metering: authority, Execution: authority,
		TaskPeer: tls.Certificate{Certificate: [][]byte{[]byte("task-peer")}, PrivateKey: struct{}{}},
		BFFPeer:  &x509.Certificate{Raw: []byte("bff-peer")}, PreviewTTL: time.Minute, LeaseTTL: time.Minute}
	for _, tc := range []struct {
		name    string
		origins tasks.TaskLoginOriginRegistrar
		want    error
	}{
		{"verification only", nil, tasks.Invalid}, {"with source authority", ports, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, err := NewBFF(cfg, BFFDependencies{DB: &sql.DB{}, Identity: ports, Origins: tc.origins,
				Eligibility: ports, Materials: ports, Runtime: ports, Claims: ports, Results: ports})
			if err != tc.want || (h != nil) != (tc.want == nil) {
				t.Fatalf("装配结果=%v，期望=%v", err, tc.want)
			}
		})
	}
}

func TestControlPeer(t *testing.T) {
	allowed := &x509.Certificate{Raw: []byte("controlled peer")}
	for _, tc := range []struct {
		name  string
		state *tls.ConnectionState
		want  int
	}{
		{"verified", &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{allowed}}}, 204},
		{"unverified", &tls.ConnectionState{PeerCertificates: []*x509.Certificate{allowed}}, 403},
		{"wrong", &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{{Raw: []byte("wrong")}}}}, 403},
		{"plaintext", nil, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := requireControlPeer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(204)
			}), allowed)
			req := httptest.NewRequest("GET", "/internal/v1/tasks", nil)
			req.TLS = tc.state
			req.Header.Set("X-Client-Cert", "controlled peer")
			res := httptest.NewRecorder()
			h.ServeHTTP(res, req)
			if res.Code != tc.want {
				t.Fatalf("status=%d want=%d", res.Code, tc.want)
			}
		})
	}
}
