package taskcoordinator

import (
	"context"
	"errors"
	"slices"

	auth "github.com/dashu-ai-lab/dashu-task/internal/task-authorization"
)

// CurrentTaskPolicy 读当前员工、对象及项目策略；调用方已通过会话认证。
// 实现方必须自行核对主体和对象归属，不能把已登录或未收到事实视为允许。
// 空项目仅代表无项目任务，仍须由权威策略明确判断，不得当作通配符。
type CurrentTaskPolicy interface {
	AllowsAction(ctx context.Context, p Principal, action, object string) (bool, error)
	AssessTaskInput(ctx context.Context, p Principal, in Input) (CurrentTaskInputFacts, error)
}

// CurrentTaskInputFacts 只描述项目执行方式和输入策略，不携带定价或预算资格。
// 各集合均须显式返回；空模式集合表示明确拒绝所有模式。
type CurrentTaskInputFacts struct {
	Modes, Missing, Outputs []string
	Issues                  []Issue
}

// CurrentTaskBudgetScope 读取预算资格，不读取余额或发生预占。
// 非 nil 空组表示已确认没有预算组；未知资格必须返回错误或 nil 组。
type CurrentTaskBudgetScope interface {
	BudgetScope(ctx context.Context, p Principal, project string) (unit string, groups []string, err error)
}

// ProjectTaskScope 是项目下游所需的最小查询范围，不传递会话凭据或任务正文。
// 项目标识只在其所属租户、环境、通道内有意义。
type ProjectTaskScope struct {
	Tenant, Environment, Lane, Employee, Project string
}

// ProjectTaskAccess 是项目拥有者基于当前项目状态和成员权限返回的决定。
// 必须回显完整范围，未知决定不能解释为允许；非成员或不可发起任务应明确拒绝。
type ProjectTaskAccess struct {
	Scope    ProjectTaskScope
	Decision string
}

const (
	ProjectTaskAllowed = "ALLOW"
	ProjectTaskDenied  = "DENY"
)

// CurrentProjectTaskAccess 只读项目拥有者的当前成员资格及任务发起权限。
// 不使用项目列表、旧快照或 Governance 自有权限表实现此接口。
type CurrentProjectTaskAccess interface {
	CheckProjectTaskAccess(context.Context, ProjectTaskScope) (ProjectTaskAccess, error)
}

// currentTaskEligibility 只组合在线读侧，不持久化或缓存任何允许决定。
// 预算资格端口只接收可信主体及项目，不接收任务正文或客户端预算组。
type currentTaskEligibility struct {
	projects CurrentProjectTaskAccess
	policy   CurrentTaskPolicy
	budget   CurrentTaskBudgetScope
}

// NewCurrentTaskEligibility 显式注入项目、任务策略与预算范围的真实拥有者。
// 构造通过仅表示端口已提供，不代表对端可用或已完成部署。
func NewCurrentTaskEligibility(
	projects CurrentProjectTaskAccess, policy CurrentTaskPolicy, budget CurrentTaskBudgetScope,
) (TaskEligibilitySource, error) {
	if projects == nil || policy == nil || budget == nil {
		return nil, Invalid
	}
	return &currentTaskEligibility{projects: projects, policy: policy, budget: budget}, nil
}

// checkProject 仅检查非空项目的发起资格；无项目仍须通过独立任务策略。
// 对端范围不匹配或返回未知决定属于权威故障，不是明确的业务拒绝。
func (s *currentTaskEligibility) checkProject(ctx context.Context, p Principal, project string) error {
	if project == "" {
		return nil
	}
	scope := ProjectTaskScope{p.Tenant, p.Environment, p.Lane, p.Employee, project}
	access, err := s.projects.CheckProjectTaskAccess(ctx, scope)
	if err := currentEligibilityError(ctx, err); err != nil {
		return err
	}
	if access.Scope != scope {
		return PolicyDown
	}
	switch access.Decision {
	case ProjectTaskAllowed:
		return nil
	case ProjectTaskDenied:
		return Forbidden
	default:
		return PolicyDown
	}
}

// Authorize 由策略拥有者判断动作及对象；错误与明确拒绝保持不同语义。
func (s *currentTaskEligibility) Authorize(ctx context.Context, p Principal, action, object string) error {
	if !p.valid() {
		return Unauthorized
	}
	if !id(action) || (object != "" && !id(object)) {
		return Invalid
	}
	if ctx.Err() != nil {
		return PolicyDown
	}
	// 此处只有预览和创建动作的 object 是明确的项目标识；任务 ID 不当作项目 ID。
	if action == "task.preview" || action == "task.create" {
		if err := s.checkProject(ctx, p, object); err != nil {
			return err
		}
	}
	allow, err := s.policy.AllowsAction(ctx, p, action, object)
	if err := currentEligibilityError(ctx, err); err != nil {
		return err
	}
	if !allow {
		return Forbidden
	}
	return nil
}

// Eligibility 每次读取项目内可用模式；只有选择的模式允许时才查预算资格。
// 材料审批、运行配置及预算余额仍由现有用例独立检查。
func (s *currentTaskEligibility) Eligibility(ctx context.Context, p Principal, in Input) (AssessmentFacts, error) {
	if !p.valid() {
		return AssessmentFacts{}, Unauthorized
	}
	if !validMode(in.Mode) || (in.Project != "" && !id(in.Project)) {
		return AssessmentFacts{}, Invalid
	}
	if ctx.Err() != nil {
		return AssessmentFacts{}, PolicyDown
	}
	input, err := normalize(in)
	if err != nil {
		return AssessmentFacts{}, err
	}
	// 提交可能发生在预览之后，必须重新核对项目资格，不能复用先前的允许决定。
	if err := s.checkProject(ctx, p, input.Project); err != nil {
		return AssessmentFacts{}, err
	}
	policy, err := s.policy.AssessTaskInput(ctx, p, input)
	if err := currentEligibilityError(ctx, err); err != nil {
		return AssessmentFacts{}, err
	}
	modes := policy.Modes
	if !validModes(modes) {
		return AssessmentFacts{}, PolicyDown
	}
	if !slices.Contains(modes, in.Mode) {
		return AssessmentFacts{}, Forbidden
	}
	unit, groups, err := s.budget.BudgetScope(ctx, p, in.Project)
	if err := currentEligibilityError(ctx, err); err != nil {
		return AssessmentFacts{}, err
	}
	if !id(unit) || len(unit) > 32 || !validCurrentGroups(groups) {
		return AssessmentFacts{}, PolicyDown
	}
	facts := AssessmentFacts{Modes: modes, Unit: unit, Groups: slices.Clone(groups),
		Missing: policy.Missing, Issues: policy.Issues, Outputs: policy.Outputs}
	if !validAssessment(unpricedAssessment(facts)) {
		return AssessmentFacts{}, PolicyDown
	}
	return facts, nil
}

// 未返回完整组数据和已确认没有组是两种不同结果；拒绝无效或重复标识。
func validCurrentGroups(groups []string) bool {
	if groups == nil || len(groups) > 100 {
		return false
	}
	seen := make(map[string]bool, len(groups))
	for _, group := range groups {
		if !id(group) || seen[group] {
			return false
		}
		seen[group] = true
	}
	return true
}

// 丢弃上游错误细节，取消时也不得继续使用已返回的许可。
func currentEligibilityError(ctx context.Context, err error) error {
	switch {
	case ctx.Err() != nil:
		return PolicyDown
	case err == nil:
		return nil
	case errors.Is(err, Forbidden):
		return Forbidden
	default:
		return PolicyDown
	}
}

// admissionEvaluator 是消费侧判定端口；任务业务用例不依赖授权模块实现。
// 只有本防腐层引用授权模块的公开值模型和应用入口，反向依赖不存在。
type admissionEvaluator interface {
	Evaluate(context.Context, auth.AdmissionRequest, auth.EligibilityEvidence) (auth.Decision, error)
}

// taskInputPreflight 将现行任务协议的校验和事实投影交给独立授权用例。
// 资格查询仍使用真实资格端口，不依据登录成功推导任务资格。
type taskInputPreflight struct {
	eligibility TaskEligibilitySource
	admission   admissionEvaluator
}

// NewTaskInputPreflight 保持现有装配入口；远程及本地事实端口均走同一准入规则。
// 不在此创建数据库、监听端点或提供任何默认允许的来源。
func NewTaskInputPreflight(e TaskEligibilitySource, m TaskMaterialSource) (InputAuthority, error) {
	if e == nil || m == nil {
		return nil, Invalid
	}
	admission, err := auth.NewAdmission(materialFactsAdapter{source: m})
	if err != nil {
		return nil, Invalid
	}
	return &taskInputPreflight{eligibility: e, admission: admission}, nil
}

// Authorize 仍由正式业务资格所有者负责动作权限，取消的调用不产生有效权限。
func (s *taskInputPreflight) Authorize(ctx context.Context, p Principal, action, object string) error {
	if !p.valid() {
		return Unauthorized
	}
	if ctx.Err() != nil {
		return PolicyDown
	}
	err := s.eligibility.Authorize(ctx, p, action, object)
	if ctx.Err() != nil {
		return PolicyDown
	}
	return authorityError(err)
}

// AssessInputs 保持 HTTP 预览投影与原错误语义，材料规则只在授权模块维护。
// 在资格查询前复制精确材料引用，不让下游修改调用方提供的引用切片。
func (s *taskInputPreflight) AssessInputs(ctx context.Context, p Principal, in Input) (AssessmentFacts, error) {
	if !p.valid() {
		return AssessmentFacts{}, Unauthorized
	}
	in, err := normalize(in)
	if err != nil {
		return AssessmentFacts{}, err
	}
	if ctx.Err() != nil {
		return AssessmentFacts{}, PolicyDown
	}
	req := admissionRequest(p, in)
	in.Materials = slices.Clone(in.Materials)
	facts, err := s.eligibility.Eligibility(ctx, p, in)
	if ctx.Err() != nil {
		return AssessmentFacts{}, PolicyDown
	}
	if err != nil {
		return AssessmentFacts{}, authorityError(err)
	}
	// 线协议的字段完整性在消费侧验证，授权域不依赖任务预览 DTO。
	if !validAssessment(unpricedAssessment(facts)) {
		return AssessmentFacts{}, PolicyDown
	}
	decision, err := s.admission.Evaluate(ctx, req, auth.EligibilityEvidence{
		Modes: slices.Clone(facts.Modes), Blocked: len(facts.Missing) > 0 || len(facts.Issues) > 0,
		KnownGroups: facts.Groups != nil,
	})
	if err != nil {
		return AssessmentFacts{}, authorityError(err)
	}
	return projectAdmission(facts, decision)
}

// projectAdmission 只转换既有预览语义；未知或不匹配的内部判定必须失败关闭。
func projectAdmission(facts AssessmentFacts, decision auth.Decision) (AssessmentFacts, error) {
	switch {
	case decision.Outcome == auth.Allow && decision.Reason == auth.Eligible:
		return facts, nil
	case decision.Outcome == auth.Deny && decision.Reason == auth.Ineligible:
		return facts, nil
	case decision.Outcome == auth.Deny && decision.Reason == auth.MaterialUnavailable:
		// 统一提示，不泄露具体材料、版本或源系统 ACL。
		facts.Issues = []Issue{{Kind: "MISSING_MATERIAL", Message: "部分任务材料不可用，请检查材料引用。",
			Choices: []string{}}}
		return facts, nil
	default:
		return AssessmentFacts{}, PolicyDown
	}
}

// admissionRequest 显式复制授权模块需要的范围、模式及精确引用，不传递任务正文。
func admissionRequest(p Principal, in Input) auth.AdmissionRequest {
	refs := make([]auth.Ref, len(in.Materials))
	for i, ref := range in.Materials {
		refs[i] = auth.Ref{ID: ref.ID, Version: ref.Version, Digest: ref.Digest}
	}
	return auth.AdmissionRequest{
		Subject: auth.Scope{Tenant: p.Tenant, Environment: p.Environment, Employee: p.Employee,
			Device: p.Device, Lane: p.Lane},
		Project: in.Project, Mode: in.Mode, Materials: refs,
	}
}

// materialFactsAdapter 通过材料所有者的现有端口读取事实，不直接访问表。
// 逐项转换值模型，避免在两个领域间共享 DTO 或引用切片。
type materialFactsAdapter struct{ source TaskMaterialSource }

func (a materialFactsAdapter) CheckMaterials(
	ctx context.Context, scope auth.Scope, project string, refs []auth.Ref,
) ([]auth.MaterialEvidence, error) {
	input := make([]Ref, len(refs))
	for i, ref := range refs {
		input[i] = Ref{ID: ref.ID, Version: ref.Version, Digest: ref.Digest}
	}
	p := Principal{Tenant: scope.Tenant, Environment: scope.Environment, Employee: scope.Employee,
		Device: scope.Device, Lane: scope.Lane}
	facts, err := a.source.CheckMaterials(ctx, p, project, input)
	if err != nil {
		return nil, err
	}
	out := make([]auth.MaterialEvidence, len(facts))
	for i, item := range facts {
		out[i] = auth.MaterialEvidence{
			Ref: auth.Ref{ID: item.Ref.ID, Version: item.Ref.Version, Digest: item.Ref.Digest}, Visible: item.Visible,
		}
	}
	return out, nil
}
