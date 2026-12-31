// Package main 是 dashu-task 唯一组合根：Load／Validate／assemble 三个分面。
// 只有 production 一种模式；缺任一启动配置即带已登记错误码与错误描述拒绝启动。
// 不回落试点、内存 fixture、静态角色或演示身份，也不为模块配置独立监听。
// 租户作用域、受众与秘密引用来自可信环境，不采信请求自报身份或受众。
// 两库 DSN 与最小角色围栏按 database/<库名>/schema.sql 的唯一入口口径校验。
// 必需权威地址只接受 HTTPS，避免外部权威被代理或环回地址静默替换。
package main

import (
	"os"
	"strconv"
	"strings"
	"time"

	tasks "github.com/dashu-ai-lab/dashu-task/internal/task-coordinator"
)

// 运行模式与两个显式装配分面；分面由组合根选择，互不隐式降级。
// BFF 分面只装控制面入口，Worker 分面才允许挂工作负载与恢复路径。
// 分面不是候选开关，启用与否由已登记的门禁台账决定。
const (
	ModeProduction = "production" // 唯一运行模式，不提供试点或降级模式。
	FacetBFF       = "bff"        // 控制面分面，只装任务 BFF 入口。
	FacetWorker    = "worker"     // 工作负载分面，额外挂领取与恢复路径。
)

// hostAudience 是宿主可信身份受众，与领域入口的受众核验保持一致。
// 客户端自报受众不参与判定，缺 action 的旧报文同样不作为授权事实。
const hostAudience = "taskBff"

// 配置键集中登记，避免在装配与校验中散落环境变量字面量。
// 每个键都对应一项不可由默认值补齐的启动条件。
// 新增配置键必须同步在 Load、Validate 与测试的环境清理清单落地。
const (
	// 运行模式、环境、私有监听地址与显式装配分面。
	envMode        = "TASK_MODE"        // 运行模式键，只接受已登记的 production。
	envEnvironment = "TASK_ENVIRONMENT" // 环境标识键，参与五维可信作用域隔离。
	envAddress     = "TASK_HTTP_ADDR"   // 唯一私有监听地址，不设模块独立地址。
	envFacet       = "TASK_FACET"       // 装配分面键，取值为两个显式分面之一。
	// 服务端证书、私钥、CA 与客户端证书固定值。
	envTLSCert       = "TASK_TLS_CERT_FILE"    // 服务端证书路径，缺失即拒绝启动。
	envTLSKey        = "TASK_TLS_KEY_FILE"     // 服务端私钥路径，只记可信文件引用。
	envCAFile        = "TASK_CA_FILE"          // CA 信任根路径，用于校验对端证书。
	envClientCertPin = "TASK_CLIENT_CERT_FILE" // 客户端证书固定值路径，入站验真用。
	// 可信身份受众与秘密引用；秘密本身不落入配置结构或日志。
	envAudience  = "TASK_AUDIENCE"   // 宿主可信身份受众键，与身份链核验一致。
	envSecretRef = "TASK_SECRET_REF" // 秘密引用键，不读取或记录秘密明文。
	// 运行库与材料库各自独立的 DSN 和最小角色。
	envRuntimeDSN   = "TASK_RUNTIME_DSN"   // 任务运行库 DSN，与材料库角色围栏分离。
	envRuntimeRole  = "TASK_RUNTIME_ROLE"  // 任务运行库最小角色，禁止共享写身份。
	envMaterialDSN  = "TASK_MATERIAL_DSN"  // 材料库 DSN，独立连接不跨库事务。
	envMaterialRole = "TASK_MATERIAL_ROLE" // 材料库最小角色，只授予所需读权。
	// 计量、执行边界、身份与成果四类必需权威地址。
	envMeteringOrigin  = "TASK_METERING_ORIGIN"  // 计量权威 HTTPS 地址，受理前预算复核用。
	envExecutionOrigin = "TASK_EXECUTION_ORIGIN" // 执行边界权威地址，锁定运行配置用。
	envIdentityOrigin  = "TASK_IDENTITY_ORIGIN"  // 身份权威地址，在线验真可信身份链。
	envArtifactOrigin  = "TASK_ARTIFACT_ORIGIN"  // 成果权威地址，成果决定查证用。
	// 模块独立监听地址：非空即视为越权装配，按单一宿主口径拒绝。
	envModuleListen = "TASK_MODULE_ADDR" // 越权监听哨兵键，非空时强校验直接拒绝。
	// 预览与租约有效期以秒登记，非法值归零后由强校验拒绝。
	envPreviewTTLSecs = "TASK_PREVIEW_TTL_SECONDS" // 预览有效期秒数，控制预览事实可用窗口。
	envLeaseTTLSecs   = "TASK_LEASE_TTL_SECONDS"   // 领取租约秒数，续租与恢复边界同源。
)

// Config 是启动必需配置；两库 DSN 与最小角色围栏、必需权威地址均不可缺。
// 结构体不携带候选开关、试点标识或任何可回落的内存夹具引用。
// 有效期单独登记，避免在装配处出现散落的业务数字常量。
type Config struct {
	// 模式、环境、私有监听地址与显式装配分面。
	Mode        string // 运行模式，只接受已登记的 production。
	Environment string // 环境标识，参与租户与泳道隔离。
	Address     string // 唯一私有监听地址，不设模块独立地址。
	Facet       string // 装配分面，由组合根择一选择。
	// 服务端 TLS 证书、私钥与 CA 的可信文件路径。
	TLSCertFile string // 服务端证书文件路径。
	TLSKeyFile  string // 服务端私钥文件路径，只记引用不记明文。
	CAFile      string // CA 信任根文件路径。
	// 客户端证书固定值文件，用于入站工作负载证书验真。
	ClientCertFile string // 客户端证书固定值文件路径。
	// 可信身份受众与秘密引用；只记引用不记明文。
	Audience  string // 宿主可信身份受众，与身份链核验一致。
	SecretRef string // 秘密引用，禁止把明文写入配置或日志。
	// 运行库与材料库独立连接与最小角色，禁止共用写身份。
	RuntimeDSN   string // 任务运行库 DSN。
	RuntimeRole  string // 任务运行库最小角色。
	MaterialDSN  string // 材料库 DSN。
	MaterialRole string // 材料库最小角色。
	// 四类必需权威地址，均由 HTTPS 私有契约提供。
	MeteringOrigin  string // 计量权威地址。
	ExecutionOrigin string // 执行边界权威地址。
	IdentityOrigin  string // 身份权威地址。
	ArtifactOrigin  string // 成果权威地址。
	// 预览与租约有效期，非正值按缺项拒绝启动。
	PreviewTTL time.Duration // 预览有效期，控制预览事实可用窗口。
	LeaseTTL   time.Duration // 领取租约有效期，续租与恢复边界同源。
}

// Load 只从可信环境读取配置，不读请求参数、不合成默认监听或默认角色。
// 空环境返回缺项配置，由 Validate 带已登记码拒绝，不在此处补默认值。
func Load() Config {
	return Config{
		Mode: env(envMode), Environment: env(envEnvironment),
		Address: env(envAddress), Facet: env(envFacet),
		TLSCertFile: env(envTLSCert), TLSKeyFile: env(envTLSKey),
		CAFile: env(envCAFile), ClientCertFile: env(envClientCertPin),
		Audience: env(envAudience), SecretRef: env(envSecretRef),
		RuntimeDSN: env(envRuntimeDSN), RuntimeRole: env(envRuntimeRole),
		MaterialDSN: env(envMaterialDSN), MaterialRole: env(envMaterialRole),
		MeteringOrigin: env(envMeteringOrigin), ExecutionOrigin: env(envExecutionOrigin),
		IdentityOrigin: env(envIdentityOrigin), ArtifactOrigin: env(envArtifactOrigin),
		PreviewTTL: durationEnv(envPreviewTTLSecs), LeaseTTL: durationEnv(envLeaseTTLSecs),
	}
}

// env 读取并裁剪可信环境值，空值一律按缺项处理。
// 不做大小写折叠、别名兼容或历史键回退，避免形成双轨配置。
func env(name string) string { return strings.TrimSpace(os.Getenv(name)) }

// durationEnv 把正整数秒转为具名时长，非法值归零后由强校验拒绝。
// 不采用主机时区或本地默认值换算，保持有效期口径单一。
func durationEnv(name string) time.Duration {
	value, err := strconv.Atoi(env(name))
	if err != nil || value <= 0 {
		return 0
	}
	return time.Duration(value) * time.Second
}

// Validate 强校验环境、TLS/CA 与客户端证书固定值、可信身份受众、两库 DSN
// 角色围栏、秘密引用与必需权威地址；缺项返回已登记带码错误，不降级放行。
// 校验顺序与具体缺项无关，任何一项不满足都返回同一个已登记码与描述。
func Validate(cfg Config) error {
	// 模式、环境与分面是装配前提，缺项不进入后续校验。
	if cfg.Mode != ModeProduction || cfg.Environment == "" ||
		(cfg.Facet != FacetBFF && cfg.Facet != FacetWorker) {
		return tasks.Invalid
	}
	// 私有监听不得是环回或空地址；地址只由可信环境给出。
	if cfg.Address == "" || strings.Contains(cfg.Address, "localhost") ||
		strings.HasPrefix(cfg.Address, "127.0.0.1") {
		return tasks.Invalid
	}
	// 模块独立监听会形成第二套连接地址，按 D2 的单一宿主口径拒绝。
	if env(envModuleListen) != "" {
		return tasks.Invalid
	}
	// 证书、CA、客户端固定值、受众、秘密引用与两类有效期缺一不可。
	if cfg.TLSCertFile == "" || cfg.TLSKeyFile == "" || cfg.CAFile == "" ||
		cfg.ClientCertFile == "" || cfg.Audience != hostAudience || cfg.SecretRef == "" ||
		cfg.PreviewTTL <= 0 || cfg.LeaseTTL <= 0 {
		return tasks.Invalid
	}
	// 两库 DSN 与最小角色都不得为空，连接与角色分别登记。
	if cfg.RuntimeDSN == "" || cfg.RuntimeRole == "" ||
		cfg.MaterialDSN == "" || cfg.MaterialRole == "" {
		return tasks.Invalid
	}
	// 两库不得共用连接、最小角色或写身份，避免跨领域共享写权限。
	if cfg.RuntimeDSN == cfg.MaterialDSN || cfg.RuntimeRole == cfg.MaterialRole {
		return tasks.Invalid
	}
	// 必需权威地址齐备且均为 HTTPS，权威不可用不在此伪造事实。
	if !authorityOriginsComplete(cfg) {
		return tasks.Invalid
	}
	return nil
}

// authorityOriginsComplete 核对必需权威地址均为 HTTPS，且没有回落本机地址。
// 地址只作非空与形态核验，不在此发起网络调用或推断权威可用性。
func authorityOriginsComplete(cfg Config) bool {
	for _, origin := range []string{
		cfg.MeteringOrigin, cfg.ExecutionOrigin, cfg.IdentityOrigin, cfg.ArtifactOrigin,
	} {
		if !strings.HasPrefix(origin, "https://") || strings.Contains(origin, "localhost") ||
			strings.Contains(origin, "127.0.0.1") {
			return false
		}
	}
	return true
}
