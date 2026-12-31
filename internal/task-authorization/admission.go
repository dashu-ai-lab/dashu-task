// Package taskauthorization 负责只读任务授权判定，不拥有任务状态、凭据或数据库。
package taskauthorization

import (
	"context"
	"errors"
	"slices"
)

// Outcome 是内部三态判定，不是 HTTP 状态或任务状态。
type Outcome uint8

const (
	// Undetermined 为零值，未初始化的决定不能意外放行。
	Undetermined Outcome = iota
	// Allow 只允许继续当前阶段，不代表模型调用、预算或执行委托已获准。
	Allow
	// Deny 表示有完整事实支持的负面判定，可以提示用户修正输入。
	Deny
)

// Reason 只表达安全的拒绝类别，不披露不可访问对象的存在性。
type Reason uint8

const (
	// UnknownEvidence 包括缺失或互相冲突的事实，不等价于没有权限。
	UnknownEvidence Reason = iota
	// Eligible 表示本次准入涉及的事实均满足要求。
	Eligible
	// Ineligible 表示资格所有者已经确认存在阻断项或模式不允许。
	Ineligible
	// MaterialUnavailable 不区分对象不存在、撤权和当前主体未获权限。
	MaterialUnavailable
)

// Decision 仅对当次事实读取有效，不是可复用的授权凭证。
// Outcome 决定是否可以进入后续步骤；Reason 用于将拒绝映射为已有业务提示。
// 决策中不携带被拒绝的材料 ID、原文、凭据和上游错误详情。
// 重新提交、领取或成果回读均应由各自用例重新请求当前事实。
type Decision struct {
	Outcome Outcome
	Reason  Reason
}

// Scope 是授权模块的主体范围，由边界适配器从可信调用上下文转换。
// 租户、环境、lane 是独立隔离维度，不能因员工 ID 相同而跨范围匹配。
// 设备用于保留认证上下文，并不代表该设备拥有对应资源。
// 本值模型只传标识，不接收会话、令牌或 Identity 内部实体。
type Scope struct {
	Tenant, Environment, Employee, Device, Lane string
}

// Ref 精确绑定对象版本及摘要，不能只按对象 ID 判断访问权。
// 三个字段共同作为回执关联键；旧版本或相同版本的错误摘要均不是有效证据。
// 值模型独立于任务协调器、资源目录和源系统的 JSON 序列化契约。
type Ref struct{ ID, Version, Digest string }

// AdmissionRequest 只携带当前材料判定所需的范围和执行模式，不包含任务正文。
type AdmissionRequest struct {
	// Subject 必须来自已认证的调用上下文，不能从材料所属账号推导。
	Subject Scope
	// Project 限定当前用途的项目权限，空值仅代表个人范围。
	Project string
	// Mode 是当前请求模式，不能因另一模式获准就允许当前模式。
	Mode string
	// Materials 可能重复引用同一版本，查询时可以去重但不能丢弃其他版本。
	Materials []Ref
}

// EligibilityEvidence 表达资格所有者的当前事实投影，而非控制面传入的授权声明。
// KnownGroups 区分已知无组与未知组；Blocked 表示明确缺权限或存在阻断项。
type EligibilityEvidence struct {
	// Modes 的 nil 表示权威未提供模式事实；空切片表示没有获准模式。
	Modes []string
	// Blocked 只接受已确认的业务事实，不能把上游超时转换为 true。
	Blocked bool
	// KnownGroups 为 false 时不得继续到发布检查或预算估算。
	KnownGroups bool
}

// MaterialEvidence 必须逐项对应精确请求；不可见与不存在使用同一负面事实。
type MaterialEvidence struct {
	Ref     Ref
	Visible bool
}

// MaterialSource 由材料事实所有者的只读适配器实现，不允许授权域直接读其库。
// 适配器应核验调用范围及其当前授权，不信任提交时的旧权限快照。
// 不允许将查询失败、缺失回执或读取半途失败解释为全部不可见或全部可见。
// 已确认对象不存在时也必须返回对应引用的不可见事实。
// 正常返回必须覆盖所有请求引用，按任意顺序返回，不需要材料正文。
// 调用方传入的是本次查询的独立副本，适配器不能用它建立长期授权缓存。
type MaterialSource interface {
	CheckMaterials(context.Context, Scope, string, []Ref) ([]MaterialEvidence, error)
}

// ErrEvidenceUnavailable 区分证据缺失、冲突或超时与明确拒绝。
var ErrEvidenceUnavailable = errors.New("task authorization evidence unavailable")

// Admission 组合准入规则与材料事实端口；无正向授权缓存及默认事实来源。
// 实例只保存构造时注入的端口；判定所需集合全部在当次栈帧中创建。
// 可以让不同请求共享实例，但端口实现自身必须支持并发调用。
type Admission struct{ materials MaterialSource }

// NewAdmission 在装配时拒绝缺失端口；没有材料的任务也不例外，
// 防止正常启动后第一次使用材料才发现授权组件不完整。
func NewAdmission(materials MaterialSource) (*Admission, error) {
	if materials == nil {
		return nil, ErrEvidenceUnavailable
	}
	return &Admission{materials: materials}, nil
}

// Evaluate 使用本次已校验的资格事实，按需在线查询材料权限。
// 资格明确阻断时不查询材料；依赖返回成功也不能覆盖已取消的请求。
// 即使材料为空，也先要求资格事实完整，避免无材料成为绕过权限的方式。
// 使用调用方传递的同一个 context 约束端口，不创建脱离请求的新调用。
// 本用例不锁定跨域事实，后续受理及发送阶段仍须按自身契约重验。
func (a *Admission) Evaluate(ctx context.Context, req AdmissionRequest, facts EligibilityEvidence) (Decision, error) {
	if ctx.Err() != nil || !req.valid() {
		return Decision{}, ErrEvidenceUnavailable
	}
	decision := decideEligibility(req.Mode, facts)
	if decision.Outcome == Undetermined {
		return decision, ErrEvidenceUnavailable
	}
	if decision.Outcome != Allow {
		return decision, nil
	}
	return a.VerifyMaterials(ctx, req.Subject, req.Project, req.Materials)
}

// VerifyMaterials 只判定源材料的当前可见性，供已有独立资格策略的用例使用。
// 通过不代表工作流对象、资源动作或执行获准；不应为复用本规则而构造虚假的任务资格。
func (a *Admission) VerifyMaterials(ctx context.Context, p Scope, project string, items []Ref) (Decision, error) {
	if ctx.Err() != nil || !p.valid() || !validMaterialRefs(items) {
		return Decision{}, ErrEvidenceUnavailable
	}
	if len(items) == 0 {
		return Decision{Allow, Eligible}, nil
	}
	// 在调用外部端口前保存精确引用集合，避免适配器修改入参影响回执校验。
	refs, expected := distinctMaterials(items)
	evidence, err := a.materials.CheckMaterials(ctx, p, project, refs)
	if ctx.Err() != nil {
		return Decision{}, ErrEvidenceUnavailable
	}
	if err != nil {
		return Decision{}, err // 保留事实所有者的错误，由消费方映射既有协议。
	}
	decision := decideMaterials(expected, evidence)
	if decision.Outcome == Undetermined {
		return decision, ErrEvidenceUnavailable
	}
	return decision, nil
}

// valid 核对内部请求必需范围及引用；具体协议格式由入口适配器负责。
// 项目为空表示个人范围，不允许缺失租户、环境、员工、设备或 lane。
func (r AdmissionRequest) valid() bool {
	return r.Subject.valid() && r.Mode != "" && validMaterialRefs(r.Materials)
}

// valid 禁止在缺少可信主体维度时查询材料事实。
func (p Scope) valid() bool {
	return p.Tenant != "" && p.Environment != "" && p.Employee != "" && p.Device != "" && p.Lane != ""
}

// validMaterialRefs 拒绝只能定位对象、不能定位确切版本及内容的请求。
func validMaterialRefs(items []Ref) bool {
	for _, ref := range items {
		if ref.ID == "" || ref.Version == "" || ref.Digest == "" {
			return false
		}
	}
	return true
}

// decideEligibility 是纯规则，已明确阻断的资格不依赖组成员事实。
func decideEligibility(mode string, facts EligibilityEvidence) Decision {
	if facts.Modes == nil || mode == "" {
		return Decision{}
	}
	if facts.Blocked || !slices.Contains(facts.Modes, mode) {
		return Decision{Deny, Ineligible}
	}
	if !facts.KnownGroups {
		return Decision{}
	}
	return Decision{Allow, Eligible}
}

// distinctMaterials 保持首次引用顺序，同时建立不受返回顺序影响的校验集合。
func distinctMaterials(materials []Ref) ([]Ref, map[Ref]bool) {
	refs := make([]Ref, 0, len(materials))
	expected := make(map[Ref]bool, len(materials))
	for _, ref := range materials {
		if !expected[ref] {
			expected[ref] = true
			refs = append(refs, ref)
		}
	}
	return refs, expected
}

// decideMaterials 要求完整的一对一证据。重复、错版本、错摘要或部分回执均无法判定。
// 即使已发现一个不可见对象，也需要验证其余回执是否完整，避免掩盖权威故障。
func decideMaterials(expected map[Ref]bool, evidence []MaterialEvidence) Decision {
	if len(expected) != len(evidence) {
		return Decision{}
	}
	visible := true
	for _, item := range evidence {
		if !expected[item.Ref] {
			return Decision{}
		}
		delete(expected, item.Ref)
		visible = visible && item.Visible
	}
	if !visible {
		return Decision{Deny, MaterialUnavailable}
	}
	return Decision{Allow, Eligible}
}
