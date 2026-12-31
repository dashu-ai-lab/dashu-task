// Package taskprivate 装配选定的私有入口，不为缺失的领域权威合成默认值。
package taskprivate

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"net/http"
	"time"

	tasks "github.com/dashu-ai-lab/dashu-task/internal/task-coordinator"
)

// AuthorityHTTPS 每个目标有独立的 HTTPS origin 和信任根，禁止意外共享外部代理。
type AuthorityHTTPS struct {
	Origin string
	Roots  *x509.CertPool
}

// BFFConfig 与业务依赖分开；部署必须额外配置验证客户端证书的私有监听。
// TaskPeer 用来访问费率、预算和执行能力；BFFPeer 则是入站控制面工作负载证书。
type BFFConfig struct {
	Metering, Execution  AuthorityHTTPS
	TaskPeer             tls.Certificate
	BFFPeer              *x509.Certificate
	PreviewTTL, LeaseTTL time.Duration
}

// BFFDependencies 全部是领域端口；不允许以静态角色、空材料或本地路径替代权威。
type BFFDependencies struct {
	DB          *sql.DB
	Identity    tasks.Authenticator
	Origins     tasks.TaskLoginOriginRegistrar
	Eligibility tasks.TaskEligibilitySource
	Materials   tasks.TaskMaterialSource
	Runtime     tasks.RuntimeSource
	Claims      tasks.ClaimAuthority
	Results     tasks.ResultAuthority
}

// NewBFF 只创建控制面专用 handler，不挂载 Worker 或运行恢复路径。
// TLS 验证控制面工作负载，领域 Authenticator 仍负责逐请求核验用户凭据和受众。
func NewBFF(cfg BFFConfig, d BFFDependencies) (http.Handler, error) {
	if d.DB == nil || d.Identity == nil || d.Origins == nil || d.Eligibility == nil || d.Materials == nil ||
		d.Runtime == nil || d.Claims == nil || d.Results == nil || cfg.BFFPeer == nil ||
		len(cfg.BFFPeer.Raw) == 0 || cfg.BFFPeer.IsCA || cfg.PreviewTTL <= 0 || cfg.LeaseTTL <= 0 {
		return nil, tasks.Invalid
	}
	authority, err := assembleAuthority(cfg, d)
	if err != nil {
		return nil, err
	}
	svc, err := tasks.NewWithResults(d.DB, authority, cfg.PreviewTTL, d.Claims, cfg.LeaseTTL, d.Results)
	if err != nil {
		return nil, err
	}
	// 验证凭据不等于登记来源；后台任务提交前仍需独立来源权威确认。
	svc, err = svc.WithTaskLoginOrigins(d.Origins)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	if err := svc.MountTaskBFF(mux, d.Identity); err != nil {
		return nil, err
	}
	return requireControlPeer(mux, cfg.BFFPeer), nil
}

func assembleAuthority(cfg BFFConfig, d BFFDependencies) (tasks.Authority, error) {
	inputs, err := tasks.NewTaskInputPreflight(d.Eligibility, d.Materials)
	if err != nil {
		return nil, err
	}
	// 任务只消费计量和执行能力的 HTTPS 契约，没有跨域库配置入口。
	tariffs, err := tasks.NewHTTPSTariffs(cfg.Metering.Origin, cfg.Metering.Roots, cfg.TaskPeer)
	if err != nil {
		return nil, err
	}
	budget, err := tasks.NewHTTPSBudget(cfg.Metering.Origin, cfg.Metering.Roots, cfg.TaskPeer)
	if err != nil {
		return nil, err
	}
	bounds, err := tasks.NewHTTPSExecutionBounds(cfg.Execution.Origin, cfg.Execution.Roots, cfg.TaskPeer)
	if err != nil {
		return nil, err
	}
	pricing, err := tasks.NewBoundedPricingSource(tariffs, bounds)
	if err != nil {
		return nil, err
	}
	assessment, err := tasks.NewBoundedAssessment(inputs, pricing)
	if err != nil {
		return nil, err
	}
	policy, err := tasks.NewLiveTaskPolicy(assessment, budget)
	if err != nil {
		return nil, err
	}
	return tasks.NewCatalogAuthority(policy, d.Runtime)
}

func requireControlPeer(next http.Handler, cert *x509.Certificate) http.Handler {
	pin := bytes.Clone(cert.Raw)
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		state := req.TLS
		if state == nil || len(state.VerifiedChains) == 0 || len(state.VerifiedChains[0]) == 0 ||
			!bytes.Equal(state.VerifiedChains[0][0].Raw, pin) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, req)
	})
}
