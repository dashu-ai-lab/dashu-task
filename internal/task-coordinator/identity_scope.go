package taskcoordinator

// 本文件集中可信身份作用域与宿主受众／领域动作分域，不承载判权缓存。
// 租户、环境、主体、设备与泳道只从已验真 Principal 提取，不从标头或报文自报取值。
// CONFIRM 与 EXECUTE、DEBUG 与 RELEASE 各自独立受众，不因路径相同跨档回落。
// DEBUG/RELEASE 输入受众是联评设计值，只作静态分域登记，不作运行时登记或放行。
// 宿主受众与领域动作须同时核验，单字段来源回执不构成权威事实。
// 静态校验与隔离测试不提级为联签、真实联验或生产放行证据。

import "net/http"

const (
	audienceRuntimeRead   = "runtimeRead"                   // 运行配置读取受众，与阶段动作同时核验。
	audienceTaskRecovery  = "taskRecovery"                  // 本机恢复受众，不用于 Worker 主动领取。
	phaseConfirm          = "CONFIRM"                       // 预览确认阶段，只按基础档坐标读取。
	phaseExecute          = "EXECUTE"                       // 执行阶段，须在线验真当前领取与配置。
	purposeDebug          = "DEBUG"                         // 调试用途，与正式发布输入读取分域。
	purposeRelease        = "RELEASE"                       // 正式发布用途，不回退纯值 DEBUG 路径。
	audienceInputDebug    = "dashu-task:INPUT_READ:DEBUG"   // 联评设计值受众，只作静态分域登记。
	audienceInputRelease  = "dashu-task:INPUT_READ:RELEASE" // 联评设计值受众，不作运行时登记。
	operationDebugInputs  = "readWorkflowDebugInputs"       // 调试输入读取操作，与 DEBUG 受众配对。
	operationReleaseInput = "readWorkflowReleaseInput"      // 发布输入读取操作，与 RELEASE 受众配对。
)

// TrustedScope 是已验真身份链提取的五维可信作用域。
// 值模型只持标识，不持会话、令牌或任何请求自报字段。
type TrustedScope struct {
	Tenant      string // 租户维度，跨租户不匹配。
	Environment string // 环境维度，与租户共同构成隔离边界。
	Employee    string // 已验真主体，不是请求自报的员工字段。
	Device      string // 设备上下文，不代表该设备拥有资源权限。
	Lane        string // 泳道维度，跨泳道的事实不参与判定。
}

// trustedScope 只取已验真 Principal；零值或字段不全即失败关闭。
func trustedScope(p Principal) (TrustedScope, error) {
	if !p.valid() {
		return TrustedScope{}, Unauthorized
	}
	return TrustedScope{p.Tenant, p.Environment, p.Employee, p.Device, p.Lane}, nil
}

// selfReportedKeys 是请求不得自报的身份、受众与旧 action 字段。
// 出现即拒绝，不按请求形状放宽判权，也不为旧报文补造字段。
var selfReportedKeys = [...]string{
	"tenant_id", "employee_id", "device_thumbprint", "lane_key", "audience", "action",
}

// rejectSelfReported 拒绝自报身份或 action 旧报文，返回已登记拒绝码。
// 标头与查询参数一并检查，不因字段位置不同放宽入口边界。
// 拒绝发生在身份链验真之前，不把单字段来源回执当作权威事实。
func rejectSelfReported(r *http.Request) error {
	for _, key := range selfReportedKeys {
		if len(r.Header.Values(key)) != 0 || r.URL.Query().Has(key) {
			return Unauthorized
		}
	}
	return nil
}

// verifyAudiencePhase 同时核验宿主受众与读取阶段，未知组合失败关闭。
// CONFIRM 与 EXECUTE 各有用途，阶段本身不提高权限，也不跨档回落。
// 阶段取自入口查询串，只读作配对输入，不据此补造主体、泳道或受众。
func verifyAudiencePhase(audience, phase string) error {
	if audience != audienceRuntimeRead {
		return Unauthorized
	}
	if phase != phaseConfirm && phase != phaseExecute {
		return Invalid
	}
	return nil
}

// inputPurposePairs 是联评设计值的静态分域登记，不是运行时受众登记。
// DEBUG 受众不得读 RELEASE 输入，RELEASE 受众不得回落纯值 DEBUG 路径。
var inputPurposePairs = map[string]string{
	audienceInputDebug:   operationDebugInputs,
	audienceInputRelease: operationReleaseInput,
}

// verifyInputPurpose 核对输入读取受众与操作配对；候选受众不注册路由。
func verifyInputPurpose(audience, operation string) error {
	registered, ok := inputPurposePairs[audience]
	if !ok || registered != operation {
		return Unauthorized
	}
	return nil
}
