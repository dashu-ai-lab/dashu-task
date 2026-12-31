package taskcoordinator

import (
	"context"
	"errors"
	"regexp"
	"strings"
)

// BackgroundDispatchSource owns current action grants, capacity and exact-task access.
// The task owner is attribution, not a replacement for the authenticated workload.
// Capacity is a poll-time signal, not a reservation or permission to send a model call.
// Sources must not access the locked task row from a separate transaction.
type BackgroundDispatchSource interface {
	AuthorizeWorker(context.Context, WorkerPrincipal, string) error
	Capacity(context.Context, WorkerPrincipal) (bool, error)
	CheckDispatch(context.Context, WorkerPrincipal, WorkerTaskScope, string) (bool, error)
}

// BackgroundClaimEvidence owns delegation bootstrap and recovery evidence.
// Lease expiry by itself is never proof that the previous invocation is safe to retry.
type BackgroundClaimEvidence interface {
	BootstrapWorker(context.Context, WorkerPrincipal, WorkerBinding) (string, error)
	RecoverWorker(context.Context, WorkerPrincipal, WorkerBinding) (RecoveryEvidence, error)
}

// backgroundModelPolicy 组合单模型后台任务的领取、读取、续租及目标验权前置检查。
// 目标验权需要独立动作和精确任务授权，模型使用权仍由 RuntimeAuthorizationSource 确认。
// 协调试点不开放执行绑定和回写；显式执行装配才可请求这些独立动作。
type backgroundModelPolicy struct {
	BackgroundDispatchSource
	BackgroundClaimEvidence
	input     InputAuthority
	execution bool
	confirm   interface {
		Confirm(context.Context, Principal, Config) error
	}
}

// NewBackgroundModelPolicy requires every authority explicitly; there is no local allow fallback.
func NewBackgroundModelPolicy(
	source BackgroundDispatchSource, evidence BackgroundClaimEvidence, input InputAuthority, config Authority,
) (WorkerAuthority, error) {
	if source == nil || evidence == nil || input == nil || config == nil {
		return nil, Invalid
	}
	return newBackgroundModelPolicy(source, evidence, input, config), nil
}

// newBackgroundModelPolicy 默认只提供协调动作；显式执行装配可开启回写动作。
func newBackgroundModelPolicy(
	source BackgroundDispatchSource, evidence BackgroundClaimEvidence, input InputAuthority, config Authority,
) *backgroundModelPolicy {
	return &backgroundModelPolicy{BackgroundDispatchSource: source, BackgroundClaimEvidence: evidence,
		input: input, confirm: config}
}

const (
	backgroundTargetAction = "runtime.target.authorize"
	workerBindingAction    = "task.execution-binding.read"
	workerConfigReadAction = "runtime.configuration.read"
	workerEventAction      = "worker.claim.event"
	workerCompleteAction   = "worker.claim.complete"
)

// backgroundPolicyAction 描述事实存储支持的动作；每个动作须有独立授权。
func backgroundPolicyAction(action string) bool {
	switch action {
	case "worker.claim", "worker.claim.read", "worker.claim.renew", backgroundTargetAction,
		workerBindingAction, workerConfigReadAction, workerEventAction, workerCompleteAction:
		return true
	default:
		return false
	}
}

func (a *backgroundModelPolicy) AuthorizeWorker(ctx context.Context, w WorkerPrincipal, action string) error {
	if !w.valid() {
		return Unauthorized
	}
	if !backgroundPolicyAction(action) {
		return Forbidden
	}
	// 读领取、导出执行绑定和回写是不同动作，不能用协调权限替代。
	switch action {
	case workerBindingAction, workerConfigReadAction, workerEventAction, workerCompleteAction:
		if !a.execution {
			return Forbidden
		}
	}
	return authorityError(a.BackgroundDispatchSource.AuthorizeWorker(ctx, w, action))
}

// Keep the Harness plan gate when composing the dispatch policy. The claim
// evidence provider may expose trusted Worker capabilities; without it, deny.
func (a *backgroundModelPolicy) SupportsHarnessPlan(ctx context.Context, w WorkerPrincipal, profile Ref, schema int) (bool, error) {
	if !w.valid() || !profile.valid() || schema <= 0 {
		return false, nil
	}
	capabilities, ok := a.BackgroundClaimEvidence.(HarnessWorkerCapabilities)
	if !ok {
		return false, nil
	}
	return capabilities.SupportsHarnessPlan(ctx, w, profile, schema)
}

func (a *backgroundModelPolicy) Capacity(ctx context.Context, w WorkerPrincipal) (bool, error) {
	if !w.valid() {
		return false, Unauthorized
	}
	available, err := a.BackgroundDispatchSource.Capacity(ctx, w)
	if err != nil {
		return false, authorityError(err)
	}
	return available, nil
}

func (a *backgroundModelPolicy) Permit(
	ctx context.Context, w WorkerPrincipal, task WorkerTaskScope, action string,
) (bool, error) {
	if err := a.AuthorizeWorker(ctx, w, action); err != nil {
		return false, err
	}
	// Keep cross-scope candidates and unsupported tools away from the policy providers.
	if !singleModelBackground(w, task) {
		return false, nil
	}
	allowed, err := a.CheckDispatch(ctx, w, task, action)
	if err != nil || !allowed {
		return dispatchResult(err)
	}
	// Recheck the exact persisted task input instead of trusting the submission-time preview.
	// Missing/invalid evidence is different from a known denial; never skip a task on outage.
	facts, err := a.input.AssessInputs(ctx, task.Owner, task.Input)
	if err != nil {
		return dispatchResult(err)
	}
	if !validAssessment(unpricedAssessment(facts)) {
		return false, PolicyDown
	}
	if !has(facts.Modes, "BACKGROUND") || len(facts.Missing) != 0 || len(facts.Issues) != 0 {
		return false, nil
	}
	if facts.Groups == nil {
		return false, PolicyDown
	}
	// Confirm the sealed model and release fence last. The decision does not reserve quota.
	if err := a.confirm.Confirm(ctx, task.Owner, task.Config); err != nil {
		return dispatchResult(err)
	}
	if ctx.Err() != nil {
		return false, PolicyDown
	}
	return true, nil
}

func dispatchResult(err error) (bool, error) {
	// Only an explicit permission denial may be treated as an ineligible task by Pull.
	if err == nil || errors.Is(err, Forbidden) {
		return false, nil
	}
	return false, authorityError(err)
}

func singleModelBackground(w WorkerPrincipal, task WorkerTaskScope) bool {
	p, in, c := task.Owner, task.Input, task.Config
	if !p.valid() || p.Tenant != w.Tenant || p.Environment != w.Environment || p.Lane != w.Lane ||
		!id(task.TaskID) || !id(task.AttemptID) || in.Mode != "BACKGROUND" || c.Mode != "BACKGROUND" ||
		c.Environment != w.Environment || c.Lane != w.Lane || in.Base != c.Base || !c.Ref.valid() ||
		!c.Model.valid() || len(in.Resources) != 0 || len(c.Resources) != 0 || len(c.Fences) != 1 {
		return false
	}
	// A model-only pilot must not inherit tool or dependency bindings from the base configuration.
	f := c.Fences[0]
	return f.Resource == c.Model && id(f.Binding) && f.Generation > 0 && len(c.Dependencies) == 0 &&
		((c.Project == nil && in.Project == "") || (c.Project != nil && *c.Project == in.Project))
}

// AssessmentAuthority reads live authorization, exact material visibility and
// execution eligibility. Estimate uses the confirmed resource/tool selection,
// returns one quote per fence, and must not infer prices from catalog existence.
type AssessmentAuthority interface {
	InputAuthority
	Estimate(context.Context, Principal, Input, ConfigFacts) (PriceEstimate, error)
}

// InputAuthority owns current authorization and input preflight, not prices.
type InputAuthority interface {
	Authorize(context.Context, Principal, string, string) error
	AssessInputs(context.Context, Principal, Input) (AssessmentFacts, error)
}

// TaskEligibilitySource evaluates actions, execution modes and input policy in
// the current employee scope. Material access is checked separately.
type TaskEligibilitySource interface {
	Authorize(context.Context, Principal, string, string) error
	Eligibility(context.Context, Principal, Input) (AssessmentFacts, error)
}

// TaskMaterialSource checks exact immutable refs in the current project scope.
// Absent and inaccessible materials share the same negative decision. A read
// failure is an error, not a negative decision or a partially successful batch.
type TaskMaterialSource interface {
	CheckMaterials(context.Context, Principal, string, []Ref) ([]MaterialDecision, error)
}

type MaterialDecision struct {
	Ref     Ref
	Visible bool
}

type EstimatedResource struct {
	Resource string `json:"resource"`
	Units    string `json:"units"`
}
type AssessmentFacts struct {
	Modes, Missing, Outputs []string
	Issues                  []Issue
	Unit                    string
	Groups                  []string
}

func unpricedAssessment(f AssessmentFacts) Assessment {
	return Assessment{
		Budget: Budget{Status: "UNKNOWN", Units: "0", Unit: f.Unit},
		Modes:  f.Modes, Missing: f.Missing, Issues: f.Issues, Outputs: f.Outputs,
	}
}

type FenceQuote struct {
	Fence Fence
	Units string // explicit zero is permitted only for a non-model resource
}
type PriceEstimate struct {
	Unit   string
	Quotes []FenceQuote
}
type BudgetDemand struct {
	Unit      string
	Groups    []string
	Estimates []EstimatedResource
}

// ResolveForAssessment supplies the exact profile that this request will use.
// The policy must not call it for input that fails preflight.
type ResolveForAssessment func() (ConfigFacts, error)

var quoteUnits = regexp.MustCompile(`^(0|[1-9][0-9]{0,15})(\.[0-9]{1,8})?$`)

func budgetDemand(f ConfigFacts, input AssessmentFacts, price PriceEstimate) (BudgetDemand, error) {
	if input.Groups == nil || price.Unit != input.Unit || len(price.Quotes) != len(f.Fences) || len(f.Fences) == 0 {
		return BudgetDemand{}, PolicyDown
	}
	pending := make(map[Fence]bool, len(f.Fences))
	for _, fence := range f.Fences {
		if pending[fence] {
			return BudgetDemand{}, PolicyDown
		}
		pending[fence] = true
	}
	d := BudgetDemand{Unit: price.Unit, Groups: input.Groups, Estimates: make([]EstimatedResource, 0, len(price.Quotes))}
	for _, quote := range price.Quotes {
		if !pending[quote.Fence] || !quoteUnits.MatchString(quote.Units) {
			return BudgetDemand{}, PolicyDown
		}
		delete(pending, quote.Fence)
		if strings.Trim(quote.Units, "0.") == "" {
			if quote.Fence.Resource == f.Model {
				return BudgetDemand{}, PolicyDown
			}
			continue
		}
		d.Estimates = append(d.Estimates, EstimatedResource{quote.Fence.Resource.ID, quote.Units})
	}
	if len(d.Estimates) == 0 {
		return BudgetDemand{}, PolicyDown
	}
	return d, nil
}

// BudgetReader is read-only. AVAILABLE never substitutes for a gateway hold.
type BudgetReader interface {
	CheckBudget(context.Context, Principal, string, BudgetDemand) (Budget, error)
}
type LiveTaskPolicy struct {
	facts  AssessmentAuthority
	budget BudgetReader
}

func NewLiveTaskPolicy(f AssessmentAuthority, b BudgetReader) (*LiveTaskPolicy, error) {
	if f == nil || b == nil {
		return nil, Invalid
	}
	return &LiveTaskPolicy{f, b}, nil
}
func (s *LiveTaskPolicy) Authorize(ctx context.Context, p Principal, action, object string) error {
	if !p.valid() {
		return Unauthorized
	}
	return authorityError(s.facts.Authorize(ctx, p, action, object))
}
func (s *LiveTaskPolicy) Assess(ctx context.Context, p Principal, in Input, resolve ResolveForAssessment) (Assessment, error) {
	if !p.valid() {
		return Assessment{}, Unauthorized
	}
	in, e := normalize(in)
	if e != nil {
		return Assessment{}, e
	}
	f, e := s.facts.AssessInputs(ctx, p, in)
	if e != nil {
		return Assessment{}, authorityError(e)
	}
	a := unpricedAssessment(f)
	if !validAssessment(a) {
		return Assessment{}, PolicyDown
	}
	// Do not query balances for a blocked or unauthorized input. A valid estimate
	// is mandatory before an eligible request can be accepted.
	if len(a.Missing) > 0 || len(a.Issues) > 0 || !has(a.Modes, in.Mode) {
		return a, nil
	}
	if f.Groups == nil || resolve == nil {
		return Assessment{}, PolicyDown
	}
	config, e := resolve()
	if e != nil {
		return Assessment{}, authorityError(e)
	}
	if !validateFacts(p, resolution(in), config) {
		return Assessment{}, PolicyDown
	}
	price, e := s.facts.Estimate(ctx, p, in, config)
	if e != nil {
		return Assessment{}, authorityError(e)
	}
	demand, e := budgetDemand(config, f, price)
	if e != nil {
		return Assessment{}, e
	}
	a.Budget, e = s.budget.CheckBudget(ctx, p, in.Project, demand)
	if e != nil {
		return Assessment{}, authorityError(e)
	}
	if a.Budget.Unit != f.Unit || !validAssessment(a) {
		return Assessment{}, PolicyDown
	}
	return a, nil
}
