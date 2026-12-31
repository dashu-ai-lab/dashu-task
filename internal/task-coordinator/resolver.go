package taskcoordinator

import (
	"context"
	"maps"
	"slices"
	"sort"
)

// RuntimeSource reads a coherent, current, authorized publication snapshot for
// the requested base and explicit resource selection. It must consult the
// authoritative resource and delivery sources, verify actual entry blocking,
// supported engine/location and current resource/tool authorization, and fail
// closed on unknown facts. The old in-memory catalog's capability_ref alone
// cannot prove a binding generation or a runtime-config version.
type RuntimeSource interface {
	Snapshot(context.Context, Principal, ResolutionInput) (RuntimeSnapshot, error)
}
type RuntimeSnapshot struct {
	Base, Model                     Ref
	LogicalModel, BindingGeneration string
	Entries                         []RuntimeEntry
	// HarnessPlan is selected by the authoritative source, never the task caller.
	// The source validates template variables against the approved template schema.
	HarnessPlan *HarnessPlan
}
type RuntimeEntry struct {
	Kind       string
	Resource   Ref
	Binding    string
	Generation int64
	// AuthorizedTools is the precise currently allowed MCP tool set, not all
	// tools advertised by a server or credential capability.
	AuthorizedTools []string
	Dependencies    []RuntimeDependency
}
type RuntimeDependency struct {
	Resource      Ref
	RequiredTools []string
}

// RuntimeExecutionScope 绑定可信员工、设备与请求的部署范围；Project 为空只表示个人范围。
type RuntimeExecutionScope struct {
	Principal
	Base                  Ref
	Project, Engine, Mode string
}

// RuntimePublicationFact 是发布/配置拥有者返回的基础配置与依赖闭包。
// Entries 中的 AuthorizedTools 不属于发布事实，不能参与最终授权。
type RuntimePublicationFact struct {
	Scope RuntimeExecutionScope
	Plan  RuntimeSnapshot
}

type RuntimePublicationRead interface {
	ReadRuntimePublication(context.Context, Principal, ResolutionInput) (RuntimePublicationFact, error)
}

// RuntimeUse 描述本次必须整体授权的精确绑定。MCP 只携带请求中显式选择的工具。
type RuntimeUse struct {
	Fence Fence
	Kind  string
	Tools []string
}

type RuntimeExecutionCheck struct {
	Scope      RuntimeExecutionScope
	Uses       []RuntimeUse
	PlanDigest string
	Digest     string
}

type RuntimeExecutionDecision struct{ CheckDigest, State string }

// RuntimeExecutionPolicy 必须检查基础配置和所有 Uses 的当前员工执行权，
// 包括模型、每个 MCP 工具、依赖、工件及指定引擎/执行位置的生效与阻断。
// ALLOWED 只适用于整个检查；DENIED 是明确拒绝，未知或依赖故障不得返回允许。
type RuntimeExecutionPolicy interface {
	EvaluateRuntimeExecution(context.Context, RuntimeExecutionCheck) (RuntimeExecutionDecision, error)
}

type currentRuntime struct {
	publication RuntimePublicationRead
	policy      RuntimeExecutionPolicy
}

// NewCurrentRuntimeSource 分离发布事实和在线执行许可，不缓存决定、不发放执行凭据。
func NewCurrentRuntimeSource(publication RuntimePublicationRead, policy RuntimeExecutionPolicy) (RuntimeSource, error) {
	if publication == nil || policy == nil {
		return nil, Invalid
	}
	return &currentRuntime{publication, policy}, nil
}

func (s *currentRuntime) Snapshot(ctx context.Context, p Principal, in ResolutionInput) (RuntimeSnapshot, error) {
	if !p.valid() {
		return RuntimeSnapshot{}, Unauthorized
	}
	if ctx.Err() != nil {
		return RuntimeSnapshot{}, PolicyDown
	}
	if !in.Base.valid() || in.Engine != "HARNESS" || !validMode(in.Mode) || (in.Project != nil && !id(*in.Project)) {
		return RuntimeSnapshot{}, Invalid
	}
	req, err := snapshotReadInput(in)
	if err != nil {
		return RuntimeSnapshot{}, err
	}
	scope := RuntimeExecutionScope{Principal: p, Base: in.Base, Engine: in.Engine, Mode: in.Mode}
	if in.Project != nil {
		scope.Project = *in.Project
	}
	published, err := s.publication.ReadRuntimePublication(ctx, p, req)
	if ctx.Err() != nil {
		return RuntimeSnapshot{}, PolicyDown
	}
	if err != nil {
		return RuntimeSnapshot{}, authorityError(err)
	}
	if published.Scope != scope {
		return RuntimeSnapshot{}, PolicyDown
	}
	plan, check, err := runtimeExecutionCheck(scope, in, published.Plan)
	if err != nil {
		return RuntimeSnapshot{}, err
	}
	if ctx.Err() != nil {
		return RuntimeSnapshot{}, PolicyDown
	}
	decision, err := s.policy.EvaluateRuntimeExecution(ctx, check)
	// 旧响应、错范围及取消均不得放行；拒绝也必须对应同一完整检查。
	if ctx.Err() != nil || err != nil || decision.CheckDigest != check.Digest {
		return RuntimeSnapshot{}, PolicyDown
	}
	switch decision.State {
	case "ALLOWED":
		return plan, nil
	case "DENIED":
		return RuntimeSnapshot{}, Forbidden
	default:
		return RuntimeSnapshot{}, PolicyDown
	}
}

// runtimeExecutionCheck 先构造待授权候选并验证依赖闭包，不采纳发布方提供的工具权限。
// 只在整批获准后才能返回候选；包括未被遍历的额外节点在内的非闭包记录一律拒绝。
func runtimeExecutionCheck(scope RuntimeExecutionScope, in ResolutionInput,
	plan RuntimeSnapshot) (RuntimeSnapshot, RuntimeExecutionCheck, error) {
	sels, err := normalizeSelections(in.Resources)
	if err != nil {
		return RuntimeSnapshot{}, RuntimeExecutionCheck{}, err
	}
	if len(plan.Entries) == 0 || len(plan.Entries) > 201 {
		return RuntimeSnapshot{}, RuntimeExecutionCheck{}, PolicyDown
	}
	requested := make(map[Ref][]string, len(sels))
	for _, sel := range sels {
		if sel.Kind == "MCP" {
			requested[sel.Resource] = sel.Tools
		}
	}
	plan.Entries = slices.Clone(plan.Entries)
	for i := range plan.Entries {
		entry := &plan.Entries[i]
		entry.AuthorizedTools = append([]string{}, requested[entry.Resource]...)
	}
	facts, err := compose(scope.Principal, in, plan)
	if err != nil {
		return RuntimeSnapshot{}, RuntimeExecutionCheck{}, err
	}
	fences := slices.Clone(facts.Fences)
	if facts.HarnessPlan != nil {
		fences = append(fences, facts.HarnessPlan.ArtifactFences...)
	}
	if len(fences) != len(plan.Entries) {
		return RuntimeSnapshot{}, RuntimeExecutionCheck{}, PolicyDown
	}
	// 沿用已校验的绑定顺序，使权威返回的原始行顺序变化不改变检查标识。
	byRef := make(map[Ref]RuntimeEntry, len(plan.Entries))
	for _, entry := range plan.Entries {
		byRef[entry.Resource] = entry
	}
	check := RuntimeExecutionCheck{Scope: scope, Uses: make([]RuntimeUse, 0, len(fences))}
	graph := make([]RuntimeEntry, 0, len(fences))
	for _, fence := range fences {
		entry := byRef[fence.Resource]
		graph = append(graph, entry)
		check.Uses = append(check.Uses, RuntimeUse{fence, entry.Kind, slices.Clone(entry.AuthorizedTools)})
	}
	// 决定还须绑定依赖边，防止节点和版本相同但依赖关系不同的检查共享一个决定。
	check.PlanDigest = digest(struct {
		Facts ConfigFacts
		Graph []RuntimeEntry
	}{facts, graph})
	check.Digest = digest(check)
	return plan, check, nil
}

// TaskPolicy owns live access, material, budget and execution-mode checks.
type TaskPolicy interface {
	Authorize(context.Context, Principal, string, string) error
	Assess(context.Context, Principal, Input, ResolveForAssessment) (Assessment, error)
}

// CatalogAuthority implements composition and exact original-profile checks.
// It has no default source, and cannot create execution credentials.
type CatalogAuthority struct {
	policy TaskPolicy
	source RuntimeSource
}

func NewCatalogAuthority(p TaskPolicy, r RuntimeSource) (*CatalogAuthority, error) {
	if p == nil || r == nil {
		return nil, Invalid
	}
	return &CatalogAuthority{p, r}, nil
}
func (a *CatalogAuthority) Authorize(ctx context.Context, p Principal, action, object string) error {
	return a.policy.Authorize(ctx, p, action, object)
}
func (a *CatalogAuthority) Assess(ctx context.Context, p Principal, in Input, resolve ResolveForAssessment) (Assessment, error) {
	return a.policy.Assess(ctx, p, in, resolve)
}

// Resolve 用原始请求校验正式发布快照；进程内读侧与远程读侧遵守同一边界。
func (a *CatalogAuthority) Resolve(ctx context.Context, p Principal, r ResolutionInput) (ConfigFacts, error) {
	if !p.valid() {
		return ConfigFacts{}, Unauthorized
	}
	if ctx.Err() != nil {
		return ConfigFacts{}, PolicyDown
	}
	req, err := snapshotReadInput(r)
	if err != nil {
		return ConfigFacts{}, err
	}
	snap, err := a.source.Snapshot(ctx, p, req)
	// 即使来源没有遵守取消信号，也不得采纳已经过期的读取结果。
	if ctx.Err() != nil {
		return ConfigFacts{}, PolicyDown
	}
	if err != nil {
		return ConfigFacts{}, authorityError(err)
	}
	return compose(p, r, snap)
}

// snapshotReadInput 隔离读侧输入；选择项的工具切片也必须复制。
// 不允许适配器对范围或工具原地改写后，再用改写后的请求校验自己的结果。
func snapshotReadInput(r ResolutionInput) (ResolutionInput, error) {
	resources, err := normalizeSelections(r.Resources)
	if err != nil {
		return ResolutionInput{}, err
	}
	r.Resources = resources
	if r.Project != nil {
		project := *r.Project
		r.Project = &project
	}
	return r, nil
}
func (a *CatalogAuthority) Confirm(ctx context.Context, p Principal, c Config) error {
	r := ResolutionInput{c.Base, c.Resources, c.Engine, c.Mode, c.Project}
	f, e := a.Resolve(ctx, p, r)
	if e != nil {
		return e
	}
	if digest(f) != digest(c.ConfigFacts) {
		return Conflict
	}
	return nil
}
func compose(p Principal, r ResolutionInput, s RuntimeSnapshot) (ConfigFacts, error) {
	if s.Base != r.Base || !s.Model.valid() || !id(s.LogicalModel) || !id(s.BindingGeneration) || len(s.Entries) > 201 {
		return ConfigFacts{}, Conflict
	}
	sel, e := normalizeSelections(r.Resources)
	if e != nil {
		return ConfigFacts{}, e
	}
	r.Resources = sel
	entries := map[string]RuntimeEntry{}
	for _, v := range s.Entries {
		if !v.Resource.valid() || !id(v.Binding) || v.Generation < 1 || v.Generation > 9007199254740991 || v.Dependencies == nil || v.AuthorizedTools == nil {
			return ConfigFacts{}, PolicyDown
		}
		if _, ok := entries[v.Resource.ID]; ok {
			return ConfigFacts{}, PolicyDown
		}
		entries[v.Resource.ID] = v
	}
	explicit := map[string]Selection{}
	for _, v := range sel {
		explicit[v.Resource.ID] = v
	}
	model, ok := entries[s.Model.ID]
	if !ok || model.Resource != s.Model || model.Kind != "MODEL" {
		return ConfigFacts{}, Conflict
	}
	f := ConfigFacts{Base: r.Base, Model: s.Model, LogicalModel: s.LogicalModel, Resources: sel, Dependencies: []Ref{}, Fences: []Fence{}, Engine: r.Engine, Mode: r.Mode, Project: r.Project, Environment: p.Environment, Lane: p.Lane, BindingGeneration: s.BindingGeneration}
	state := map[string]uint8{}
	deps := map[string]Ref{}
	var walk func(Ref) error
	walk = func(ref Ref) error {
		v, ok := entries[ref.ID]
		if !ok || v.Resource != ref {
			return Conflict
		}
		if state[ref.ID] == 1 {
			return Conflict
		}
		if state[ref.ID] == 2 {
			return nil
		}
		switch v.Kind {
		case "MODEL":
			if ref != s.Model {
				return Conflict
			}
		case "MCP":
			x, ok := explicit[ref.ID]
			if !ok || x.Resource != ref || x.Kind != "MCP" {
				return Forbidden
			}
			for _, k := range x.Tools {
				if !has(v.AuthorizedTools, k) {
					return Forbidden
				}
			}
		case "SKILL", "PLUGIN":
		default:
			return Conflict
		}
		if x, ok := explicit[ref.ID]; ok && (x.Kind != v.Kind || x.Resource != ref) {
			return Conflict
		}
		state[ref.ID] = 1
		f.Fences = append(f.Fences, Fence{ref, v.Binding, v.Generation})
		for _, d := range v.Dependencies {
			if !d.Resource.valid() || d.RequiredTools == nil {
				return PolicyDown
			}
			entry, ok := entries[d.Resource.ID]
			if !ok || entry.Resource != d.Resource {
				return Conflict
			}
			if entry.Kind == "MCP" {
				x, ok := explicit[d.Resource.ID]
				if !ok || x.Resource != d.Resource {
					return Forbidden
				}
				for _, k := range d.RequiredTools {
					if !id(k) || !has(x.Tools, k) {
						return Forbidden
					}
				}
			} else if len(d.RequiredTools) != 0 {
				return PolicyDown
			}
			deps[d.Resource.ID] = d.Resource
			if e := walk(d.Resource); e != nil {
				return e
			}
		}
		state[ref.ID] = 2
		return nil
	}
	if e = walk(s.Model); e != nil {
		return ConfigFacts{}, e
	}
	for _, v := range sel {
		if e = walk(v.Resource); e != nil {
			return ConfigFacts{}, e
		}
	}
	for _, v := range deps {
		f.Dependencies = append(f.Dependencies, v)
	}
	sort.Slice(f.Dependencies, func(i, j int) bool { return f.Dependencies[i].ID < f.Dependencies[j].ID })
	sort.Slice(f.Fences, func(i, j int) bool { return f.Fences[i].Resource.ID < f.Fences[j].Resource.ID })
	if h := s.HarnessPlan; h != nil {
		if !h.valid() {
			return ConfigFacts{}, PolicyDown
		}
		kinds := []string{"HARNESS_PROFILE", "PLATFORM_PROMPT", "PROMPT"}
		for i, fence := range h.ArtifactFences {
			x, ok := entries[fence.Resource.ID]
			if !ok || x.Resource != fence.Resource || x.Kind != kinds[i] || x.Binding != fence.Binding ||
				x.Generation != fence.Generation || len(x.AuthorizedTools) != 0 || len(x.Dependencies) != 0 {
				return ConfigFacts{}, Conflict
			}
		}
		locked := *h
		locked.TemplateVars = maps.Clone(h.TemplateVars)
		locked.BuiltinTools = slices.Clone(h.BuiltinTools)
		locked.ArtifactFences = slices.Clone(h.ArtifactFences)
		if h.EnterpriseTemplate != nil {
			ref := *h.EnterpriseTemplate
			locked.EnterpriseTemplate = &ref
		}
		f.HarnessPlan = &locked
	}
	if !validateFacts(p, r, f) {
		return ConfigFacts{}, PolicyDown
	}
	return f, nil
}
func has(items []string, k string) bool {
	for _, v := range items {
		if v == k {
			return true
		}
	}
	return false
}
