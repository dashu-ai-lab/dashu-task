package main

// 本文件是唯一装配分面：production 只注入真实适配器与已验真证书。
// internal/task-private.NewBFF 与 MountWithWorker 是两个显式分面，
// 由组合根按配置择一装配，互不隐式降级、不共用条件式候选开关。
// 证书、CA 与客户端证书固定值从可信路径读取，失败带已登记码拒绝启动。
// 两库连接与最小角色由外部注入并已在 Validate 校验围栏，不在此跨库共用。
// 装配结果只是可启动的私有监听，不代表门禁解除、联签或生产放行。
// 任何缺端口、缺证书或证书不可解析的情况都按失败关闭处理。
// PublicWire 收口公共响应头后交给同一 TLS 监听，不为调度或领取另设地址。
// 计划调度经进程内受理端口调用协调模块，不访问自身 HTTP、不写运行库仓储。
// 装配只读候选登记状态，不按请求形状、缺头或验权失败切换契约档位。
// 装配失败一律返回带已登记码与描述的错误，不回落内存夹具或静态角色。

import (
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/pem"
	"net/http"
	"os"

	tasks "github.com/dashu-ai-lab/dashu-task/internal/task-coordinator"
	"github.com/dashu-ai-lab/dashu-task/internal/task-private"
)

// External 是 production 装配必需的真实权威端口，缺项失败关闭。
// 不注入内存 fixture、静态角色、演示身份或自定义环回适配器。
// 领域应用端口由调用方定义，组合根只做注入不做业务判定。
type External struct {
	// 运行库连接、领域权威与入站身份适配器。
	DB        *sql.DB             // 任务运行库连接，由外部注入且不与材料库共用。
	Authority tasks.Authority     // 任务域判权权威，供应用用例逐动作核验。
	Identity  tasks.Authenticator // 入站可信身份验真器，不接受请求自报身份。
	// 来源登记、资格证据、材料、运行配置与领取／结果权威。
	Origins     tasks.TaskLoginOriginRegistrar // 任务登录来源登记端口，受理时独立复核。
	Eligibility tasks.TaskEligibilitySource    // 资格事实来源，缺事实按失败关闭处理。
	Materials   tasks.TaskMaterialSource       // 材料权限来源，不按空材料代替权威。
	Runtime     tasks.RuntimeSource            // 运行配置来源，受理时重新取锁版事实。
	Claims      tasks.ClaimAuthority           // 领取权威，租约与纪元由领域围栏判定。
	Results     tasks.ResultAuthority          // 结果权威，终态只由权威证据推进。
	// Worker 分面专用端口；BFF 分面不使用，避免误挂在控制面监听上。
	WorkerAuthority  tasks.WorkerAuthority       // Worker 判权权威，与 BFF 受众分域。
	WorkerResults    tasks.WorkerResultAuthority // Worker 结果权威，只接收报告不改接纳。
	WorkerIdentity   tasks.WorkerAuthenticator   // Worker 身份验真器，不复用本机领取凭据。
	RecoveryIdentity tasks.RecoveryAuthenticator // 恢复身份验真器，需权威隔离证据。
}

// complete 分面核对真实端口齐全；任一缺失都不作部分装配。
// BFF 分面只要求基础端口，Worker 分面额外要求工作负载与恢复端口。
// 端口是否可用由各自权威在业务调用时核验，装配期只核非空。
// 授权模块保持纯判定，不接收连接池或仓储实例。
// 事务边界由应用用例划定，装配层不开启跨领域事务。
// 未装配操作返回已登记依赖错误，不注册可用路由。
func (e External) complete(facet string) bool {
	base := e.DB != nil && e.Authority != nil && e.Identity != nil && e.Origins != nil &&
		e.Eligibility != nil && e.Materials != nil && e.Runtime != nil &&
		e.Claims != nil && e.Results != nil
	if facet != FacetWorker {
		return base
	}
	return base && e.WorkerAuthority != nil && e.WorkerResults != nil &&
		e.WorkerIdentity != nil && e.RecoveryIdentity != nil
}

// credentials 归位 TLS 证书、CA 与客户端证书固定值，不生成自签或临时夹具。
// 任何读取或解析失败都返回已登记带码错误，原因链不进日志或响应。
// 证书固定值用于入站工作负载验真，不代表领域动作已获授权。
// 受众与领域动作仍由可信身份链在每入口同时核验。
// CONFIRM 与 EXECUTE、DEBUG 与 RELEASE 的受众分域不在此合并。
// 证书路径只来自可信环境，不以请求头或报文自报值替换。
func credentials(cfg Config) (tls.Certificate, *x509.CertPool, *x509.Certificate, error) {
	// 服务端证书与私钥成对加载，缺一不可。
	pair, err := tls.LoadX509KeyPair(cfg.TLSCertFile, cfg.TLSKeyFile)
	if err != nil {
		return tls.Certificate{}, nil, nil, tasks.Invalid
	}
	// CA 只用于验真入站工作负载证书，不接受自签或空信任根。
	caPEM, err := os.ReadFile(cfg.CAFile)
	if err != nil {
		return tls.Certificate{}, nil, nil, tasks.Invalid
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(caPEM) {
		return tls.Certificate{}, nil, nil, tasks.Invalid
	}
	// 客户端证书固定值只取已验真证书，不按请求形状放宽判权。
	clientPEM, err := os.ReadFile(cfg.ClientCertFile)
	if err != nil {
		return tls.Certificate{}, nil, nil, tasks.Invalid
	}
	block, _ := pem.Decode(clientPEM)
	if block == nil {
		return tls.Certificate{}, nil, nil, tasks.Invalid
	}
	client, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return tls.Certificate{}, nil, nil, tasks.Invalid
	}
	return pair, roots, client, nil
}

// assemble 是唯一装配入口，返回私有监听服务与关闭函数；不启动监听。
// production 通过全部启动校验也不等于放行，候选开关与门禁状态不变。
// 先复核配置、再核端口、最后读证书，任一步失败都不产生可用服务。
// 关闭函数当前不释放外部注入的连接与端口，由调用方按其生命周期管理。
// 两库独立连接、最小角色与本地事务由各领域自行持有，不跨库 JOIN。
// 静态校验、隔离测试与严格校验均不作责任域联签或真实联验证据。
// 首份门禁交付物仍由责任域签认方给出，归档不解除门禁。
func assemble(cfg Config, external External) (*http.Server, func(), error) {
	if err := Validate(cfg); err != nil {
		return nil, nil, err
	}
	// 权威端口不齐一律返回已登记依赖错误，不代判权、不回落 Mock。
	if !external.complete(cfg.Facet) {
		return nil, nil, tasks.PolicyDown
	}
	pair, roots, client, err := credentials(cfg)
	if err != nil {
		return nil, nil, err
	}
	var handler http.Handler
	// 分面择一装配，不并挂、不按请求形状切档。
	if cfg.Facet == FacetBFF {
		handler, err = assembleBFFFacet(cfg, external, pair, roots, client)
	} else {
		handler, err = assembleWorkerFacet(cfg, external)
	}
	if err != nil {
		return nil, nil, err
	}
	// 公共线规收口到单一宿主入口：含路由层 405 的追踪头与 no-store。
	handler = tasks.PublicWire(handler)
	// 统一私有 TLS 监听：强制客户端证书验真，不设模块独立地址。
	server := &http.Server{
		Addr: cfg.Address,
		TLSConfig: &tls.Config{
			MinVersion:   tls.VersionTLS12,
			Certificates: []tls.Certificate{pair},
			ClientAuth:   tls.RequireAndVerifyClientCert,
			ClientCAs:    roots,
		},
		Handler: handler,
	}
	return server, func() {}, nil
}

// assembleBFFFacet 只装配控制面专用 handler，不挂 Worker 或恢复路径。
// 计量与执行权威各自独立 origin 与信任根，不共享外部代理。
// 控制面监听不暴露四路由接纳切片、运行解析或工作负载接口。
// 预览有效期与租约有效期沿用同一份已校验配置，不另设分档。
// 预览只写预览事实，受理事务仍由协调模块自身划定。
// 依赖不可用时由领域返回带码错误，不兜底假数据或假空页。
func assembleBFFFacet(cfg Config, e External, pair tls.Certificate, roots *x509.CertPool,
	client *x509.Certificate) (http.Handler, error) {
	authority := taskprivate.AuthorityHTTPS{Origin: cfg.MeteringOrigin, Roots: roots}
	execution := taskprivate.AuthorityHTTPS{Origin: cfg.ExecutionOrigin, Roots: roots}
	// 领域依赖全部来自 External，不在此构造静态角色或本地路径事实。
	return taskprivate.NewBFF(taskprivate.BFFConfig{
		Metering: authority, Execution: execution, TaskPeer: pair,
		BFFPeer: client, PreviewTTL: cfg.PreviewTTL, LeaseTTL: cfg.LeaseTTL,
	}, taskprivate.BFFDependencies{
		DB: e.DB, Identity: e.Identity, Origins: e.Origins,
		Eligibility: e.Eligibility, Materials: e.Materials,
		Runtime: e.Runtime, Claims: e.Claims, Results: e.Results,
	})
}

// assembleWorkerFacet 显式选择 MountWithWorker，BFF 分面绝不使用该路径。
// 组内应用端口与外部 API 执行同一业务验证，不跳过幂等或条件写。
// Worker 领取凭据与本机领取凭据互不共用，旧纪元上报由领域围栏拒绝。
// 恢复路径只在同一事务退役旧领取、推进纪元后创建新领取。
// 计划调度经进程内受理端口接入，不调用自身 HTTP 或配置独立监听。
// 候选入口与 GATE_PENDING 台账不因装配成功而改变状态。
func assembleWorkerFacet(cfg Config, e External) (http.Handler, error) {
	// 根服务与工作负载服务共用同一任务域事务边界与结果权威。
	service, err := tasks.NewWithResults(
		e.DB, e.Authority, cfg.PreviewTTL, e.Claims, cfg.LeaseTTL, e.Results)
	if err != nil {
		return nil, err
	}
	worker, err := tasks.NewWorkerServiceWithResults(
		service, e.WorkerAuthority, cfg.LeaseTTL, e.WorkerResults)
	if err != nil {
		return nil, err
	}
	// Worker 分面额外挂工作负载与恢复路径，仍在同一私有监听上。
	mux := http.NewServeMux()
	if err := service.MountWithWorker(
		mux, e.Identity, worker, e.WorkerIdentity, e.RecoveryIdentity); err != nil {
		return nil, err
	}
	return mux, nil
}
