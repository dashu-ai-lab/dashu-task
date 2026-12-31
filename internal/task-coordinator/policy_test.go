package taskcoordinator

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestTaskPreviewInputBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, secondID string
		modes          []string
		selectionOK    bool
		modesOK        bool
	}{
		{"distinct_resources", "b", []string{"LOCAL", "BACKGROUND"}, true, true},
		{"same_resource_other_version", "a", []string{"LOCAL"}, false, true},
		{"unknown_mode", "b", []string{"UNDEFINED"}, true, false},
		{"repeated_mode", "b", []string{"LOCAL", "LOCAL"}, true, false},
		{"no_allowed_modes", "b", []string{}, true, true},
		{"missing_modes", "b", nil, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			digest := "sha256:" + strings.Repeat("1", 64)
			picks := []Selection{
				{Kind: "SKILL", Resource: Ref{"a", "v1", digest}, Tools: []string{}},
				{Kind: "SKILL", Resource: Ref{tc.secondID, "v2", digest}, Tools: []string{}},
			}
			if _, err := normalizeSelections(picks); (err == nil) != tc.selectionOK {
				t.Fatalf("资源选集校验错误=%v，预期通过=%v", err, tc.selectionOK)
			}
			if got := validModes(tc.modes); got != tc.modesOK {
				t.Fatalf("执行模式校验=%v，预期=%v", got, tc.modesOK)
			}
		})
	}
}

type backgroundDispatchFixture struct {
	actionErr, dispatchErr, capacityErr error
	allowed, capacity                   bool
	calls                               int
}

func (f *backgroundDispatchFixture) AuthorizeWorker(context.Context, WorkerPrincipal, string) error {
	return f.actionErr
}

func (f *backgroundDispatchFixture) CheckDispatch(
	context.Context, WorkerPrincipal, WorkerTaskScope, string,
) (bool, error) {
	f.calls++
	return f.allowed, f.dispatchErr
}

func (f *backgroundDispatchFixture) Capacity(context.Context, WorkerPrincipal) (bool, error) {
	return f.capacity, f.capacityErr
}

type backgroundConfirmFixture struct {
	Authority
	err   error
	calls int
}

func (f *backgroundConfirmFixture) Confirm(context.Context, Principal, Config) error {
	f.calls++
	return f.err
}

func backgroundPolicyTask() (WorkerPrincipal, WorkerTaskScope) {
	w := WorkerPrincipal{principal.Tenant, principal.Environment, principal.Lane, "worker"}
	in := testInput()
	in.Mode = "BACKGROUND"
	in.Project = "project"
	in.Resources = []Selection{}
	model := ref("model")
	c := Config{Ref: ref("config"), ConfigFacts: ConfigFacts{
		Base: in.Base, Model: model, Project: project(in.Project), Mode: in.Mode,
		Environment: w.Environment, Lane: w.Lane, Fences: []Fence{{model, "binding", 1}},
	}}
	return w, WorkerTaskScope{principal, "task", "attempt", in, c}
}

type backgroundCapabilityFixture struct {
	*workerFixtureAuthority
	check func(WorkerPrincipal, Ref, int) (bool, error)
}

func (f backgroundCapabilityFixture) SupportsHarnessPlan(_ context.Context, w WorkerPrincipal, profile Ref, schema int) (bool, error) {
	return f.check(w, profile, schema)
}

func TestBackgroundModelPolicyHarnessCapabilities(t *testing.T) {
	w, _ := backgroundPolicyTask()
	profile := ref("worker-profile")
	down := errors.New("capability authority unavailable")
	evidence := &workerFixtureAuthority{}
	provider := backgroundCapabilityFixture{evidence, func(got WorkerPrincipal, p Ref, schema int) (bool, error) {
		if got != w || p != profile {
			t.Fatal("capability scope changed")
		}
		switch schema {
		case 1:
			return true, nil
		case 2:
			return false, nil
		case 3:
			return false, down
		default:
			t.Fatal("invalid schema reached the capability source")
			return false, nil
		}
	}}
	for _, tc := range []struct {
		name     string
		evidence BackgroundClaimEvidence
		schema   int
		allow    bool
		err      error
	}{
		{"missing provider", evidence, 1, false, nil},
		{"supported", provider, 1, true, nil},
		{"unsupported", provider, 2, false, nil},
		{"authority down", provider, 3, false, down},
		{"invalid schema", provider, 0, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy, err := NewBackgroundModelPolicy(&backgroundDispatchFixture{}, tc.evidence, &assessmentFixture{}, &testAuthority{})
			if err != nil {
				t.Fatal(err)
			}
			ok, err := policy.(HarnessWorkerCapabilities).SupportsHarnessPlan(context.Background(), w, profile, tc.schema)
			if ok != tc.allow || !errors.Is(err, tc.err) {
				t.Fatalf("unexpected capability decision: %v %v", ok, err)
			}
		})
	}
}

func TestBackgroundModelPolicyDispatch(t *testing.T) {
	down := errors.New("authority unavailable")
	for _, tc := range []struct {
		name, block       string
		action, match     string
		dispatch, confirm error
		actionErr         error
		want              error
		calls             [3]int
		allow             bool
	}{
		{name: "eligible", allow: true, calls: [3]int{1, 1, 1}},
		{name: "unsupported action", action: "worker.claim.complete", want: Forbidden},
		{name: "workload action revoked", actionErr: Forbidden, want: Forbidden},
		{name: "workload authority unavailable", actionErr: down, want: PolicyDown},
		{name: "wrong scope", match: "lane"},
		{name: "explicit MCP", match: "tool"},
		{name: "inherited dependency", match: "dependency"},
		{name: "task access denied", dispatch: Forbidden, calls: [3]int{1}},
		{name: "task authority unavailable", dispatch: down, want: PolicyDown, calls: [3]int{1}},
		{name: "material no longer visible", block: "material", calls: [3]int{1, 1}},
		{name: "unknown groups", block: "groups", want: PolicyDown, calls: [3]int{1, 1}},
		{name: "release fence changed", confirm: Conflict, want: Conflict, calls: [3]int{1, 1, 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, task := backgroundPolicyTask()
			switch tc.match {
			case "lane":
				w.Lane = "elsewhere"
			case "tool":
				task.Input.Resources = []Selection{{Kind: "MCP", Resource: ref("tool")}}
			case "dependency":
				task.Config.Dependencies = []Ref{ref("other")}
			}
			source := &backgroundDispatchFixture{
				allowed: true, actionErr: tc.actionErr, dispatchErr: tc.dispatch,
			}
			elig := &assessmentFixture{f: AssessmentFacts{
				Modes: []string{"BACKGROUND"}, Missing: []string{}, Issues: []Issue{},
				Outputs: []string{}, Groups: []string{}, Unit: "TOKEN",
			}}
			if tc.block == "groups" {
				elig.f.Groups = nil
			}
			task.Input.Materials = []Ref{ref("material")}
			materials := materialSourceFunc(func(_ context.Context, owner Principal, p string, refs []Ref) (
				[]MaterialDecision, error,
			) {
				if owner != task.Owner || p != task.Input.Project ||
					!slices.Equal(refs, task.Input.Materials) {
					t.Error("material evidence queried in the wrong stored scope")
				}
				return []MaterialDecision{{ref("material"), tc.block != "material"}}, nil
			})
			input, err := NewTaskInputPreflight(elig, materials)
			if err != nil {
				t.Fatal(err)
			}
			confirm := &backgroundConfirmFixture{err: tc.confirm}
			policy, err := NewBackgroundModelPolicy(source, &workerFixtureAuthority{}, input, confirm)
			if err != nil {
				t.Fatal(err)
			}
			action := tc.action
			if action == "" {
				action = "worker.claim"
			}
			ok, err := policy.Permit(context.Background(), w, task, action)
			got := [3]int{source.calls, elig.calls, confirm.calls}
			if ok != tc.allow || !errors.Is(err, tc.want) || got != tc.calls {
				t.Fatalf("allowed=%v error=%v reads=%v; want %v %v %v",
					ok, err, got, tc.allow, tc.want, tc.calls)
			}
		})
	}
}

func TestBackgroundModelPolicyCapacity(t *testing.T) {
	w, _ := backgroundPolicyTask()
	for _, tc := range []struct {
		name     string
		signal   bool
		upstream error
		want     error
	}{
		{name: "available", signal: true},
		{name: "at capacity"},
		{name: "no reliable signal", signal: true, upstream: errors.New("offline"), want: PolicyDown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := &backgroundDispatchFixture{capacity: tc.signal, capacityErr: tc.upstream}
			a, err := NewBackgroundModelPolicy(
				source, &workerFixtureAuthority{}, &assessmentFixture{}, &backgroundConfirmFixture{},
			)
			if err != nil {
				t.Fatal(err)
			}
			ok, err := a.Capacity(context.Background(), w)
			if !errors.Is(err, tc.want) || ok != (tc.signal && tc.want == nil) {
				t.Fatalf("unexpected capacity decision: %v %v", ok, err)
			}
		})
	}
}

type assessmentFixture struct {
	f       AssessmentFacts
	err     error
	calls   int
	pricing func(ConfigFacts) (PriceEstimate, error)
}

func (x *assessmentFixture) Authorize(context.Context, Principal, string, string) error { return x.err }
func (x *assessmentFixture) AssessInputs(context.Context, Principal, Input) (AssessmentFacts, error) {
	x.calls++
	return x.f, x.err
}
func (x *assessmentFixture) Estimate(_ context.Context, _ Principal, _ Input, config ConfigFacts) (PriceEstimate, error) {
	return x.pricing(config)
}

func (x *assessmentFixture) Eligibility(ctx context.Context, p Principal, in Input) (AssessmentFacts, error) {
	return x.AssessInputs(ctx, p, in)
}

type materialSourceFunc func(context.Context, Principal, string, []Ref) ([]MaterialDecision, error)

func (f materialSourceFunc) CheckMaterials(
	ctx context.Context, p Principal, project string, refs []Ref,
) ([]MaterialDecision, error) {
	return f(ctx, p, project, refs)
}

type currentPolicyFake struct {
	decide func(context.Context, Principal, string, string) (bool, error)
	assess func(context.Context, Principal, Input) (CurrentTaskInputFacts, error)
}

func (f currentPolicyFake) AllowsAction(ctx context.Context, p Principal, action, object string) (bool, error) {
	return f.decide(ctx, p, action, object)
}

func (f currentPolicyFake) AssessTaskInput(ctx context.Context, p Principal, in Input) (CurrentTaskInputFacts, error) {
	return f.assess(ctx, p, in)
}

type currentBudgetFake func(context.Context, Principal, string) (string, []string, error)

func (f currentBudgetFake) BudgetScope(ctx context.Context, p Principal, project string) (string, []string, error) {
	return f(ctx, p, project)
}

type currentProjectFake func(context.Context, ProjectTaskScope) (ProjectTaskAccess, error)

func (f currentProjectFake) CheckProjectTaskAccess(
	ctx context.Context, scope ProjectTaskScope,
) (ProjectTaskAccess, error) {
	return f(ctx, scope)
}

func allowProject(_ context.Context, scope ProjectTaskScope) (ProjectTaskAccess, error) {
	return ProjectTaskAccess{Scope: scope, Decision: ProjectTaskAllowed}, nil
}

func TestCurrentTaskEligibilityRefreshesActions(t *testing.T) {
	var allow bool
	var sourceErr error
	policy := currentPolicyFake{decide: func(_ context.Context, p Principal, action, object string) (bool, error) {
		if p != principal || action != "task.create" || object != "project" {
			t.Fatalf("动作判断收到错误作用域")
		}
		return allow, sourceErr
	}}
	budget := currentBudgetFake(func(context.Context, Principal, string) (string, []string, error) {
		t.Fatal("动作检查不能查询预算")
		return "", nil, nil
	})
	source, err := NewCurrentTaskEligibility(currentProjectFake(allowProject), policy, budget)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		allow   bool
		up, err error
	}{
		{name: "允许", allow: true},
		{name: "撤回后拒绝", err: Forbidden},
		{name: "权威不可用", allow: true, up: errors.New("offline"), err: PolicyDown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			allow, sourceErr = tc.allow, tc.up
			err := source.Authorize(context.Background(), principal, "task.create", "project")
			if !errors.Is(err, tc.err) {
				t.Fatalf("授权返回 %v，预期 %v", err, tc.err)
			}
		})
	}
}

func TestCurrentTaskEligibilityReadsScopedModeAndBudget(t *testing.T) {
	for _, tc := range []struct {
		name              string
		modes, groups     []string
		policyErr, budget error
		want              error
		readsBudget       bool
	}{
		{name: "允许", modes: []string{"LOCAL"}, groups: []string{"group"}, readsBudget: true},
		{name: "无预算组", modes: []string{"LOCAL"}, groups: []string{}, readsBudget: true},
		{name: "模式撤回", modes: []string{"BACKGROUND"}, want: Forbidden},
		{name: "无项目资格", policyErr: Forbidden, want: Forbidden},
		{name: "模式事实缺失", want: PolicyDown},
		{name: "预算组事实缺失", modes: []string{"LOCAL"}, readsBudget: true, want: PolicyDown},
		{name: "重复预算组", modes: []string{"LOCAL"}, groups: []string{"g", "g"},
			readsBudget: true, want: PolicyDown},
		{name: "预算权威不可用", modes: []string{"LOCAL"}, budget: errors.New("offline"),
			readsBudget: true, want: PolicyDown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := testInput()
			in.Project = "project"
			assess := func(_ context.Context, p Principal, got Input) (CurrentTaskInputFacts, error) {
				if p != principal || got.Project != in.Project || got.Mode != in.Mode {
					t.Fatal("输入策略收到错误作用域")
				}
				return CurrentTaskInputFacts{Modes: tc.modes, Missing: []string{}, Issues: []Issue{},
					Outputs: []string{"document"}}, tc.policyErr
			}
			policy := currentPolicyFake{assess: assess}
			read := false
			budget := currentBudgetFake(func(_ context.Context, p Principal, project string) (string, []string, error) {
				if p != principal || project != in.Project || read {
					t.Fatal("预算资格收到错误作用域或重复查询")
				}
				read = true
				return "TOKEN", tc.groups, tc.budget
			})
			source, err := NewCurrentTaskEligibility(currentProjectFake(allowProject), policy, budget)
			if err != nil {
				t.Fatal(err)
			}
			facts, err := source.Eligibility(context.Background(), principal, in)
			if !errors.Is(err, tc.want) || read != tc.readsBudget {
				t.Fatalf("准入返回 %v，预算调用=%t", err, read)
			}
			complete := facts.Groups != nil && slices.Equal(facts.Groups, tc.groups) && len(facts.Outputs) == 1
			if err == nil && !complete {
				t.Fatalf("事实投影不完整：%+v", facts)
			}
		})
	}
}

func TestCurrentProjectTaskAccessRefresh(t *testing.T) {
	var decision string
	var sourceErr error
	var wrongScope bool
	var projectReads, policyReads, budgetReads int
	in := testInput()
	in.Project = "project"
	projects := currentProjectFake(func(_ context.Context, scope ProjectTaskScope) (ProjectTaskAccess, error) {
		projectReads++
		want := ProjectTaskScope{principal.Tenant, principal.Environment, principal.Lane,
			principal.Employee, in.Project}
		if scope != want {
			t.Fatalf("项目查询范围错误：%+v", scope)
		}
		if wrongScope {
			scope.Tenant = "other"
		}
		return ProjectTaskAccess{Scope: scope, Decision: decision}, sourceErr
	})
	policy := currentPolicyFake{
		decide: func(context.Context, Principal, string, string) (bool, error) {
			policyReads++
			return true, nil
		},
		assess: func(context.Context, Principal, Input) (CurrentTaskInputFacts, error) {
			policyReads++
			return CurrentTaskInputFacts{Modes: []string{"LOCAL"}, Missing: []string{},
				Issues: []Issue{}, Outputs: []string{}}, nil
		},
	}
	budget := currentBudgetFake(func(context.Context, Principal, string) (string, []string, error) {
		budgetReads++
		return "TOKEN", []string{}, nil
	})
	source, err := NewCurrentTaskEligibility(projects, policy, budget)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, decision  string
		sourceErr, want error
		wrongScope      bool
	}{
		{name: "当前允许", decision: ProjectTaskAllowed},
		{name: "撤回后立即拒绝", decision: ProjectTaskDenied, want: Forbidden},
		{name: "跨租户决定", decision: ProjectTaskAllowed, wrongScope: true, want: PolicyDown},
		{name: "未知决定", want: PolicyDown},
		{name: "项目服务故障", sourceErr: errors.New("offline"), want: PolicyDown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			decision, sourceErr, wrongScope = tc.decision, tc.sourceErr, tc.wrongScope
			projectReads, policyReads, budgetReads = 0, 0, 0
			ctx := context.Background()
			for _, action := range []string{"task.preview", "task.create"} {
				if err := source.Authorize(ctx, principal, action, in.Project); !errors.Is(err, tc.want) {
					t.Fatalf("%s 返回 %v，预期 %v", action, err, tc.want)
				}
			}
			if _, err := source.Eligibility(ctx, principal, in); !errors.Is(err, tc.want) {
				t.Fatalf("资格返回 %v，预期 %v", err, tc.want)
			}
			wantPolicy, wantBudget := 0, 0
			if tc.want == nil {
				wantPolicy, wantBudget = 3, 1
			}
			if projectReads != 3 || policyReads != wantPolicy || budgetReads != wantBudget {
				t.Fatalf("调用次数：项目=%d 策略=%d 预算=%d", projectReads, policyReads, budgetReads)
			}
		})
	}
}

func TestCurrentProjectTaskAccessDoesNotTreatOtherObjectsAsProjects(t *testing.T) {
	projects := currentProjectFake(func(context.Context, ProjectTaskScope) (ProjectTaskAccess, error) {
		t.Fatal("无项目或任务对象不应查项目发起资格")
		return ProjectTaskAccess{}, PolicyDown
	})
	policy := currentPolicyFake{decide: func(context.Context, Principal, string, string) (bool, error) {
		return false, nil
	}}
	budget := currentBudgetFake(func(context.Context, Principal, string) (string, []string, error) {
		t.Fatal("动作检查不能读取预算")
		return "", nil, PolicyDown
	})
	if _, err := NewCurrentTaskEligibility(nil, policy, budget); !errors.Is(err, Invalid) {
		t.Fatalf("缺少项目权威：%v", err)
	}
	source, err := NewCurrentTaskEligibility(projects, policy, budget)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ action, object string }{
		{"task.create", ""}, {"task.read", "task-id"}, {"runtime.configuration.resolve", "config-id"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			err := source.Authorize(context.Background(), principal, tc.action, tc.object)
			if !errors.Is(err, Forbidden) {
				t.Fatalf("仍须遵守独立任务策略：%v", err)
			}
		})
	}
}

func TestTaskInputPreflight(t *testing.T) {
	a, b := ref("a"), ref("b")
	stale := b
	stale.Version = "v2"
	wrongDigest := b
	wrongDigest.Digest = "sha256:" + strings.Repeat("b", 64)
	for _, tc := range []struct {
		name            string
		decisions       []MaterialDecision
		sourceErr, want error
		missing, block  bool
		unknownGroups   bool
	}{
		{name: "visible out of order", decisions: []MaterialDecision{{b, true}, {a, true}}},
		{name: "invisible", decisions: []MaterialDecision{{a, true}, {b, false}}, block: true},
		{name: "partial", decisions: []MaterialDecision{{a, true}}, want: PolicyDown},
		{name: "duplicate", decisions: []MaterialDecision{{a, true}, {a, true}}, want: PolicyDown},
		{name: "wrong version", decisions: []MaterialDecision{{a, true}, {stale, true}}, want: PolicyDown},
		{name: "wrong digest", decisions: []MaterialDecision{{a, true}, {wrongDigest, true}}, want: PolicyDown},
		{name: "unavailable", sourceErr: errors.New("upstream unavailable"), want: PolicyDown},
		{name: "eligibility blocks reads", missing: true},
		{name: "unknown groups block reads", unknownGroups: true, want: PolicyDown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := testInput()
			in.Project, in.Materials = "project", []Ref{a, b, a}
			elig := &assessmentFixture{f: AssessmentFacts{
				Modes: []string{"LOCAL"}, Missing: []string{}, Issues: []Issue{},
				Outputs: []string{}, Groups: []string{}, Unit: "TOKEN",
			}}
			if tc.missing {
				elig.f.Missing = []string{"task.submit"}
			}
			if tc.unknownGroups {
				elig.f.Groups = nil
			}
			source := materialSourceFunc(func(_ context.Context, p Principal, project string, refs []Ref) (
				[]MaterialDecision, error,
			) {
				if tc.missing || tc.unknownGroups || p != principal || project != in.Project ||
					!slices.Equal(refs, []Ref{a, b}) {
					t.Fatalf("unexpected material check in project %q: %v", project, refs)
				}
				return tc.decisions, tc.sourceErr
			})
			preflight, err := NewTaskInputPreflight(elig, source)
			if err != nil {
				t.Fatal(err)
			}
			facts, err := preflight.AssessInputs(context.Background(), principal, in)
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if (len(facts.Issues) != 0) != tc.block || (len(facts.Missing) != 0) != tc.missing {
				t.Fatalf("unexpected decision: %+v", facts)
			}
			if tc.block || tc.missing {
				assertBlockedBeforePricing(t, preflight, in)
			}
		})
	}
}

func TestTaskInputPreflightCancelledEvidence(t *testing.T) {
	for _, tc := range []struct {
		name     string
		material bool
	}{
		{"cancelled before eligibility", false},
		{"cancelled during material read", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			in := testInput()
			elig := &assessmentFixture{f: AssessmentFacts{
				Modes: []string{in.Mode}, Missing: []string{}, Issues: []Issue{},
				Outputs: []string{}, Groups: []string{}, Unit: "TOKEN",
			}}
			if tc.material {
				in.Materials = []Ref{ref("material")}
			} else {
				cancel()
			}
			source := materialSourceFunc(func(_ context.Context, _ Principal, _ string, refs []Ref) (
				[]MaterialDecision, error,
			) {
				cancel()
				return []MaterialDecision{{refs[0], true}}, nil
			})
			preflight, err := NewTaskInputPreflight(elig, source)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := preflight.AssessInputs(ctx, principal, in); !errors.Is(err, PolicyDown) {
				t.Fatalf("cancelled evidence must fail closed: %v", err)
			}
		})
	}
}

func assertBlockedBeforePricing(t *testing.T, preflight InputAuthority, in Input) {
	t.Helper()
	assessment, err := NewBoundedAssessment(preflight, pricingSourceFunc(
		func(context.Context, Principal, Input, ConfigFacts) (PricingSnapshot, error) {
			t.Fatal("blocked input reached pricing")
			return PricingSnapshot{}, nil
		},
	))
	if err != nil {
		t.Fatal(err)
	}
	budget := &budgetFixture{}
	policy, err := NewLiveTaskPolicy(assessment, budget)
	if err != nil {
		t.Fatal(err)
	}
	out, err := policy.Assess(context.Background(), principal, in, func() (ConfigFacts, error) {
		t.Fatal("blocked input reached runtime resolution")
		return ConfigFacts{}, nil
	})
	if err != nil || allowed(out, in.Mode) || budget.calls != 0 {
		t.Fatal(out, err, budget.calls)
	}
}

type budgetFixture struct {
	status string
	calls  int
	err    error
	want   []EstimatedResource
}

func (b *budgetFixture) CheckBudget(_ context.Context, p Principal, project string, f BudgetDemand) (Budget, error) {
	b.calls++
	if p != principal || project != "project" || f.Unit != "TOKEN" {
		return Budget{}, Forbidden
	}
	if b.want != nil {
		if digest(b.want) != digest(f.Estimates) {
			return Budget{}, PolicyDown
		}
		return Budget{b.status, "14", f.Unit}, b.err
	}
	return Budget{b.status, "10", f.Unit}, b.err
}
func TestLiveTaskPolicy(t *testing.T) {
	ctx := context.Background()
	in := testInput()
	in.Project = "project"
	f := &assessmentFixture{f: AssessmentFacts{Modes: []string{"LOCAL"}, Missing: []string{}, Outputs: []string{"summary"}, Issues: []Issue{}, Unit: "TOKEN", Groups: []string{}}}
	var runtime testAuthority
	resolve := func() (ConfigFacts, error) { return runtime.Resolve(ctx, principal, resolution(in)) }
	f.pricing = func(c ConfigFacts) (PriceEstimate, error) {
		return PriceEstimate{"TOKEN", []FenceQuote{{c.Fences[0], "10"}, {c.Fences[1], "0"}}}, nil
	}
	b := &budgetFixture{status: "AVAILABLE"}
	if _, e := NewLiveTaskPolicy(f, nil); e == nil {
		t.Fatal("accepted missing budget")
	}
	p, e := NewLiveTaskPolicy(f, b)
	if e != nil {
		t.Fatal(e)
	}
	a, e := p.Assess(ctx, principal, in, resolve)
	if e != nil || !allowed(a, "LOCAL") {
		t.Fatal(a, e)
	}
	b.status = "INSUFFICIENT"
	a, e = p.Assess(ctx, principal, in, resolve)
	if e != nil || allowed(a, "LOCAL") {
		t.Fatal("stale available budget", a, e)
	}
	f.f.Missing = []string{"material.read"}
	a, e = p.Assess(ctx, principal, in, resolve)
	if e != nil || allowed(a, "LOCAL") || b.calls != 2 || a.Budget.Status != "UNKNOWN" {
		t.Fatal("budget queried for denied input", a, e, b.calls)
	}
	f.f.Missing = []string{}
	f.f.Groups = nil
	_, e = p.Assess(ctx, principal, in, resolve)
	expectErr(t, e, PolicyDown)
	f.f.Groups = []string{}
	b.err = errors.New("database unavailable")
	_, e = p.Assess(ctx, principal, in, resolve)
	expectErr(t, e, PolicyDown)
	f.err = Forbidden
	expectErr(t, p.Authorize(ctx, principal, "task.submit", "project"), Forbidden)
	_, e = p.Assess(ctx, principal, in, resolve)
	expectErr(t, e, Forbidden)
	if f.calls != 6 || runtime.resolves.Load() != 3 {
		t.Fatalf("unexpected assessment or resolution count: %d/%d", f.calls, runtime.resolves.Load())
	}
}

func TestQuoteRequiresExactResourceClosure(t *testing.T) {
	model := Fence{ref("model"), "model-binding", 1}
	dependency := Fence{ref("plugin"), "plugin-binding", 3}
	config := ConfigFacts{Model: model.Resource, Fences: []Fence{model, dependency}}
	facts := AssessmentFacts{Unit: "TOKEN", Groups: []string{}}
	stale := dependency
	stale.Generation--
	wrongVersion := dependency
	wrongVersion.Resource.Version = "v2"
	for _, tc := range []struct {
		name   string
		quotes []FenceQuote
	}{
		{"missing dependency", []FenceQuote{{model, "10"}}},
		{"duplicate model", []FenceQuote{{model, "10"}, {model, "1"}}},
		{"stale generation", []FenceQuote{{model, "10"}, {stale, "1"}}},
		{"wrong version", []FenceQuote{{model, "10"}, {wrongVersion, "1"}}},
		{"no model charge", []FenceQuote{{model, "0.00"}, {dependency, "1"}}},
		{"not exact decimal", []FenceQuote{{model, "1e1"}, {dependency, "1"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := budgetDemand(config, facts, PriceEstimate{"TOKEN", tc.quotes})
			expectErr(t, err, PolicyDown)
		})
	}
	out, err := budgetDemand(config, facts, PriceEstimate{"TOKEN", []FenceQuote{{dependency, "1.00000001"}, {model, "10"}}})
	if err != nil || len(out.Estimates) != 2 || out.Estimates[0] != (EstimatedResource{"plugin", "1.00000001"}) {
		t.Fatal(out, err)
	}
}

func TestPostgresLivePricingPinsPreviewAndSubmission(t *testing.T) {
	ctx, _, db, _ := fixture(t, false)
	in := testInput()
	in.Project = "project"
	var runtime testAuthority
	var priced []ConfigFacts
	omitDependency := false
	facts := &assessmentFixture{f: AssessmentFacts{Modes: []string{"LOCAL"}, Missing: []string{}, Outputs: []string{}, Issues: []Issue{}, Unit: "TOKEN", Groups: []string{}}}
	var seed testAuthority
	profile, err := seed.Resolve(ctx, principal, resolution(in))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	book, err := NewStaticTariffs([]TariffVersion{tariffFixture(profile, now.Add(-time.Minute))})
	if err != nil {
		t.Fatal(err)
	}
	pricing, err := NewBoundedPricingSource(book, boundsSourceFunc(func(_ context.Context, _ Principal, _ Input, c ConfigFacts) (ExecutionBounds, error) {
		priced = append(priced, c)
		caps := []ResourceBounds{
			{Fence: c.Fences[0], MaxCalls: 3, MaxInputTokensPerCall: 1000, MaxOutputTokensPerCall: 500},
			{Fence: c.Fences[1], ToolCalls: map[string]int64{"read": 2}},
		}
		if omitDependency {
			caps = caps[:1]
		}
		return ExecutionBounds{now.Add(time.Hour), caps}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	assessment, err := NewBoundedAssessment(facts, pricing)
	if err != nil {
		t.Fatal(err)
	}
	budget := &budgetFixture{status: "AVAILABLE"}
	budget.want = []EstimatedResource{{"model", "12"}, {"mcp", "2"}}
	policy, err := NewLiveTaskPolicy(assessment, budget)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := New(db, &livePricingAuthority{testAuthority: &runtime, policy: policy}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	v, err := svc.Preview(ctx, principal, in)
	if err != nil || v.Effective == nil {
		t.Fatal(v, err)
	}
	sub := Submit{Input: in, PreviewDigest: v.Digest}
	omitDependency = true
	_, err = svc.Start(ctx, principal, "pricing-key-0001", sub)
	expectErr(t, err, PolicyDown)
	if budget.calls != 1 {
		t.Fatal("incomplete estimate reached budget ledger")
	}
	omitDependency = false
	receipt, err := svc.Start(ctx, principal, "pricing-key-0001", sub)
	if err != nil || receipt.Task == "" {
		t.Fatal(receipt, err)
	}
	replay, err := svc.Start(ctx, principal, "pricing-key-0001", sub)
	if err != nil || replay != receipt || len(priced) != 3 || runtime.resolves.Load() != 1 || runtime.confirms.Load() != 2 || budget.calls != 2 {
		t.Fatalf("quote, confirm or replay mismatch: %v %v, quotes=%d", replay, err, len(priced))
	}
	for _, c := range priced[1:] {
		if digest(c) != digest(priced[0]) {
			t.Fatal("priced a profile different from preview")
		}
	}
}

type preflightAssessmentFixture struct {
	InputAuthority
	quotes int
}

func (f *preflightAssessmentFixture) Estimate(
	_ context.Context, _ Principal, _ Input, c ConfigFacts,
) (PriceEstimate, error) {
	f.quotes++
	return PriceEstimate{"TOKEN", []FenceQuote{{c.Fences[0], "10"}, {c.Fences[1], "0"}}}, nil
}

func TestPostgresTaskPreflightRechecksBeforeAcceptance(t *testing.T) {
	ctx, _, db, _ := fixture(t, false)
	in := testInput()
	in.Project, in.Materials = "project", []Ref{ref("material")}
	elig := &assessmentFixture{f: AssessmentFacts{
		Modes: []string{"LOCAL"}, Missing: []string{}, Outputs: []string{},
		Issues: []Issue{}, Unit: "TOKEN", Groups: []string{},
	}}
	visible, checks := true, 0
	materials := materialSourceFunc(func(_ context.Context, p Principal, project string, refs []Ref) (
		[]MaterialDecision, error,
	) {
		checks++
		if p != principal || project != in.Project || !slices.Equal(refs, in.Materials) {
			t.Fatal("material check lost its scope")
		}
		return []MaterialDecision{{refs[0], visible}}, nil
	})
	preflight, err := NewTaskInputPreflight(elig, materials)
	if err != nil {
		t.Fatal(err)
	}
	facts := &preflightAssessmentFixture{InputAuthority: preflight}
	budget := &budgetFixture{status: "AVAILABLE"}
	policy, err := NewLiveTaskPolicy(facts, budget)
	if err != nil {
		t.Fatal(err)
	}
	var runtime testAuthority
	svc, err := New(db, &livePricingAuthority{testAuthority: &runtime, policy: policy}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := svc.Preview(ctx, principal, in)
	if err != nil || preview.Effective == nil {
		t.Fatal(preview, err)
	}
	visible = false
	key := "preflight-key-0001"
	sub := Submit{Input: in, PreviewDigest: preview.Digest}
	_, err = svc.Start(ctx, principal, key, sub)
	expectErr(t, err, Conflict)
	if checks != 2 || facts.quotes != 1 || budget.calls != 1 || runtime.confirms.Load() != 0 {
		t.Fatal("revoked material reached configuration confirmation, pricing or budget")
	}
	visible = true
	accepted, err := svc.Start(ctx, principal, key, sub)
	if err != nil || accepted.Task == "" || checks != 3 {
		t.Fatal(accepted, err, checks)
	}
	visible = false
	replay, err := svc.Start(ctx, principal, key, sub)
	if err != nil || replay != accepted || checks != 3 || facts.quotes != 2 || budget.calls != 2 {
		t.Fatal("accepted operation was reassessed", replay, err, checks)
	}
}

type livePricingAuthority struct {
	*testAuthority
	policy *LiveTaskPolicy
}

func (a *livePricingAuthority) Assess(ctx context.Context, p Principal, in Input, resolve ResolveForAssessment) (Assessment, error) {
	return a.policy.Assess(ctx, p, in, resolve)
}
