package taskcoordinator

import (
	"context"
	"testing"
	"time"
)

type runtimeSnapshotFunc func(context.Context, Principal, ResolutionInput) (RuntimeSnapshot, error)

func (f runtimeSnapshotFunc) Snapshot(
	ctx context.Context, p Principal, r ResolutionInput,
) (RuntimeSnapshot, error) {
	return f(ctx, p, r)
}

type runtimePublicationFunc func(context.Context, Principal, ResolutionInput) (RuntimePublicationFact, error)

func (f runtimePublicationFunc) ReadRuntimePublication(ctx context.Context, p Principal,
	in ResolutionInput) (RuntimePublicationFact, error) {
	return f(ctx, p, in)
}

type runtimeExecutionFunc func(context.Context, RuntimeExecutionCheck) (RuntimeExecutionDecision, error)

func (f runtimeExecutionFunc) EvaluateRuntimeExecution(ctx context.Context,
	check RuntimeExecutionCheck) (RuntimeExecutionDecision, error) {
	return f(ctx, check)
}

func executionPublication(p Principal, in ResolutionInput) RuntimePublicationFact {
	scope := RuntimeExecutionScope{Principal: p, Base: in.Base, Engine: in.Engine, Mode: in.Mode}
	if in.Project != nil {
		scope.Project = *in.Project
	}
	return RuntimePublicationFact{Scope: scope, Plan: RuntimeSnapshot{
		Base: in.Base, Model: ref("model"), LogicalModel: "logical", BindingGeneration: "generation",
		Entries: []RuntimeEntry{
			{Kind: "MODEL", Resource: ref("model"), Binding: "b-model", Generation: 1,
				Dependencies: []RuntimeDependency{}},
			{Kind: "MCP", Resource: ref("mcp"), Binding: "b-mcp", Generation: 2, AuthorizedTools: []string{"write"},
				Dependencies: []RuntimeDependency{}},
		},
	}}
}

func TestCurrentRuntimeSource(t *testing.T) {
	for _, tc := range []struct {
		name, state, change string
		want                error
		checks              int
	}{
		{"exact authorization", "ALLOWED", "", nil, 1},
		{"denied tool", "DENIED", "", Forbidden, 1},
		{"unknown decision", "", "", PolicyDown, 1},
		{"stale decision", "ALLOWED", "digest", PolicyDown, 1},
		{"policy down", "ALLOWED", "down", PolicyDown, 1},
		{"canceled verdict", "ALLOWED", "cancel", PolicyDown, 1},
		{"wrong publication scope", "ALLOWED", "scope", PolicyDown, 0},
		{"injected dependency", "ALLOWED", "dependency", Forbidden, 0},
		{"unreachable publication row", "ALLOWED", "extra", PolicyDown, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			verifyCurrentRuntime(t, tc.state, tc.change, tc.want, tc.checks)
		})
	}
}

func verifyCurrentRuntime(t *testing.T, state, change string, want error, wantChecks int) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	in := resolution(testInput())
	reads := 0
	publication := runtimePublicationFunc(func(_ context.Context, p Principal, req ResolutionInput) (
		RuntimePublicationFact, error) {
		fact := executionPublication(p, req)
		switch change {
		case "scope":
			fact.Scope.Device = "other-device"
		case "dependency":
			fact.Plan.Entries[0].Dependencies = []RuntimeDependency{{ref("mcp"), []string{"write"}}}
		case "extra":
			fact.Plan.Entries = append(fact.Plan.Entries, RuntimeEntry{
				"SKILL", ref("extra"), "b-extra", 1, []string{}, []RuntimeDependency{},
			})
		}
		return fact, nil
	})
	policy := runtimeExecutionFunc(func(_ context.Context, check RuntimeExecutionCheck) (
		RuntimeExecutionDecision, error) {
		reads++
		if check.Scope.Principal != principal || check.Scope.Mode != in.Mode || len(check.Uses) != 2 ||
			check.Uses[0].Kind != "MCP" || len(check.Uses[0].Tools) != 1 || check.Uses[0].Tools[0] != "read" ||
			!digestPattern.MatchString(check.PlanDigest) {
			t.Fatal("执行授权请求范围或工具不完整")
		}
		key := check.Digest
		switch change {
		case "digest":
			key = "old"
		case "down":
			return RuntimeExecutionDecision{}, PolicyDown
		case "cancel":
			cancel()
		}
		return RuntimeExecutionDecision{key, state}, nil
	})
	source, err := NewCurrentRuntimeSource(publication, policy)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := source.Snapshot(ctx, principal, in)
	expectErr(t, err, want)
	if reads != wantChecks || (err != nil && plan.Entries != nil) {
		t.Fatal("拒绝时返回了快照或不应发起的权限调用")
	}
	if err == nil && (len(plan.Entries[1].AuthorizedTools) != 1 || plan.Entries[1].AuthorizedTools[0] != "read") {
		t.Fatal("发布清单中的工具权限被错误采纳")
	}
}

func TestPostgresRuntimeRevocationBlocksAdmission(t *testing.T) {
	for _, tc := range []struct {
		name, state string
		want        error
	}{
		{"tool grant withdrawn", "DENIED", Forbidden},
		{"authority unavailable", "UNKNOWN", PolicyDown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, owner, db, _ := fixture(t, false)
			publication := runtimePublicationFunc(func(_ context.Context, p Principal, in ResolutionInput) (
				RuntimePublicationFact, error) {
				return executionPublication(p, in), nil
			})
			state, checks := "ALLOWED", 0
			policy := runtimeExecutionFunc(func(_ context.Context, c RuntimeExecutionCheck) (
				RuntimeExecutionDecision, error) {
				checks++
				return RuntimeExecutionDecision{c.Digest, state}, nil
			})
			source, err := NewCurrentRuntimeSource(publication, policy)
			if err != nil {
				t.Fatal(err)
			}
			authority, err := NewCatalogAuthority(&testAuthority{}, source)
			if err != nil {
				t.Fatal(err)
			}
			service, err := New(db, authority, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			in := testInput()
			preview, err := service.Preview(ctx, principal, in)
			if err != nil || preview.Effective == nil || checks != 1 {
				t.Fatalf("预览失败：检查次数=%d，错误=%v", checks, err)
			}
			state = tc.state
			_, err = service.Start(ctx, principal, "runtime-revoked-test-1", Submit{in, preview.Digest})
			expectErr(t, err, tc.want)
			if checks != 2 {
				t.Fatalf("提交没有重新核对当前执行权限：%d", checks)
			}
			assertNoMaterialAdmissionEffects(t, ctx, owner, &materialAdmissionOrigin{})
		})
	}
}

func TestCatalogSnapshotCallBoundary(t *testing.T) {
	for _, tc := range []struct {
		name  string
		want  error
		calls int
	}{
		{"invalid principal", Unauthorized, 0},
		{"canceled before read", PolicyDown, 0},
		{"canceled during read", PolicyDown, 1},
		{"source rewrites request", nil, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			p, project := principal, "project"
			r := resolution(testInput())
			r.Project = &project
			mcp := RuntimeEntry{"MCP", ref("mcp"), "bind-mcp", 1, []string{"read", "write"}, []RuntimeDependency{}}
			r.Resources = []Selection{{"MCP", mcp.Resource, []string{"read"}}}
			model := RuntimeEntry{"MODEL", ref("model"), "bind-model", 1, []string{}, []RuntimeDependency{}}
			if tc.name == "invalid principal" {
				p.Employee = ""
			}
			if tc.name == "canceled before read" {
				cancel()
			}
			calls := 0
			source := runtimeSnapshotFunc(func(_ context.Context, _ Principal, req ResolutionInput) (RuntimeSnapshot, error) {
				calls++
				if tc.name == "canceled during read" {
					cancel()
				}
				if tc.name == "source rewrites request" {
					*req.Project = "other-project"
					req.Resources[0].Tools[0] = "write"
				}
				return RuntimeSnapshot{Base: r.Base, Model: model.Resource, LogicalModel: "logical",
					BindingGeneration: "generation", Entries: []RuntimeEntry{model, mcp}}, nil
			})
			a, err := NewCatalogAuthority(&testAuthority{}, source)
			if err != nil {
				t.Fatal(err)
			}
			f, err := a.Resolve(ctx, p, r)
			expectErr(t, err, tc.want)
			if calls != tc.calls || project != "project" || r.Resources[0].Tools[0] != "read" {
				t.Fatalf("snapshot calls=%d, request project=%q, tools=%v", calls, project, r.Resources[0].Tools)
			}
			if tc.want == nil && (*f.Project != "project" || f.Resources[0].Tools[0] != "read") {
				t.Fatal("resolved config no longer matches original request")
			}
		})
	}
}

type snapshotFixture struct{ snapshot RuntimeSnapshot }

func (s *snapshotFixture) Snapshot(context.Context, Principal, ResolutionInput) (RuntimeSnapshot, error) {
	return s.snapshot, nil
}
func TestHarnessPlanV2(t *testing.T) {
	p := Principal{Tenant: "tenant", Environment: "env", Employee: "employee", Device: "device", Lane: "lane"}
	r := ResolutionInput{Base: ref("base"), Resources: []Selection{}, Engine: "HARNESS", Mode: "BACKGROUND"}
	makeEntry := func(kind, name string) RuntimeEntry {
		return RuntimeEntry{kind, ref(name), "bind-" + name, 1, []string{}, []RuntimeDependency{}}
	}
	model := makeEntry("MODEL", "model")
	profile, system, enterprise := makeEntry("HARNESS_PROFILE", "profile"), makeEntry("PLATFORM_PROMPT", "system"), makeEntry("PROMPT", "template")
	h := &HarnessPlan{SchemaVersion: 1, RuntimeProfile: profile.Resource, PlatformPrompt: system.Resource,
		EnterpriseTemplate: &enterprise.Resource, TemplateVars: map[string]any{"limit": 3, "style": "checklist"},
		BuiltinTools: []string{}, ArtifactFences: []Fence{}}
	entries := []RuntimeEntry{model, profile, system, enterprise}
	for _, v := range entries[1:] {
		h.ArtifactFences = append(h.ArtifactFences, Fence{v.Resource, v.Binding, v.Generation})
	}
	source := &snapshotFixture{RuntimeSnapshot{Base: r.Base, Model: model.Resource, LogicalModel: "logical",
		BindingGeneration: "generation", Entries: entries, HarnessPlan: h}}
	a, _ := NewCatalogAuthority(&testAuthority{}, source)
	ctx := context.Background()
	f, err := a.Resolve(ctx, p, r)
	if err != nil || len(f.Fences) != 1 || f.HarnessPlan == nil {
		t.Fatalf("failed to resolve separate artifact fences: %v", err)
	}
	c := Config{Ref: Ref{ID: "config", Version: "v2"}, ConfigFacts: f, Expires: time.Unix(0, 0).UTC()}
	const expected = "sha256:3b6502e6e5eae57d343c7fe47c16e98196886df1b96825df08f33046fd627e29"
	if got := configDigest(p, c); got != expected {
		t.Fatalf("v2 digest = %s", got)
	}
	if err = (&WorkerService{}).permit(ctx, WorkerPrincipal{}, p, lockedTask{config: c}, "worker.claim"); err != Forbidden {
		t.Fatalf("unknown Worker capability must deny dispatch: %v", err)
	}
	h.TemplateVars["limit"] = 4
	expectErr(t, a.Confirm(ctx, p, c), Conflict)
	h.TemplateVars["limit"] = 3
	source.snapshot.Entries[2].Generation++
	expectErr(t, a.Confirm(ctx, p, c), Conflict)
	source.snapshot.Entries[2].Generation--
	h.BuiltinTools = []string{"shell"}
	_, err = a.Resolve(ctx, p, r)
	expectErr(t, err, PolicyDown)
	h.BuiltinTools = []string{}
	t.Run("PostgresSnapshot", func(t *testing.T) {
		ctx, _, db, _ := fixture(t, false)
		s, err := New(db, a, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		res, err := s.Resolve(ctx, p, r)
		if err != nil || res.Ref.Version != "v2" {
			t.Fatalf("resolve v2: %v %v", res, err)
		}
		stored, err := s.ConfirmConfig(ctx, p, res.Ref)
		if err != nil || stored.HarnessPlan == nil || stored.HarnessPlan.TemplateVars["limit"] != float64(3) {
			t.Fatalf("confirm persisted plan: %v", err)
		}
		wrong := p
		wrong.Device = "other-device"
		_, err = s.ConfirmConfig(ctx, wrong, res.Ref)
		expectErr(t, err, NotFound)
		source.snapshot.HarnessPlan = nil
		_, err = s.ConfirmConfig(ctx, p, res.Ref)
		expectErr(t, err, Conflict)
		legacy, err := s.Resolve(ctx, p, r)
		if err != nil || legacy.Ref.Version != "v1" {
			t.Fatalf("resolve v1: %v %v", legacy, err)
		}
		stored, err = s.ConfirmConfig(ctx, p, legacy.Ref)
		if err != nil || stored.HarnessPlan != nil {
			t.Fatalf("confirm legacy plan: %v", err)
		}
	})
}

func TestCatalogComposition(t *testing.T) {
	ctx := context.Background()
	r := resolution(testInput())
	r.Resources = append(r.Resources, Selection{"SKILL", ref("skill"), []string{}})
	model := RuntimeEntry{"MODEL", ref("model"), "bind-model", 1, []string{}, []RuntimeDependency{}}
	mcp := RuntimeEntry{"MCP", ref("mcp"), "bind-mcp", 2, []string{"read", "write"}, []RuntimeDependency{}}
	skill := RuntimeEntry{"SKILL", ref("skill"), "bind-skill", 1, []string{}, []RuntimeDependency{{ref("mcp"), []string{"read"}}}}
	source := &snapshotFixture{RuntimeSnapshot{Base: r.Base, Model: model.Resource, LogicalModel: "logical", BindingGeneration: "generation", Entries: []RuntimeEntry{model, mcp, skill}}}
	a, _ := NewCatalogAuthority(&testAuthority{}, source)
	f, e := a.Resolve(ctx, principal, r)
	if e != nil || len(f.Fences) != 3 || len(f.Dependencies) != 1 || len(f.Resources[0].Tools) != 1 {
		t.Fatal(f, e)
	}
	c := Config{ConfigFacts: f}
	if e = a.Confirm(ctx, principal, c); e != nil {
		t.Fatal(e)
	}
	source.snapshot.Entries[1].Generation++
	expectErr(t, a.Confirm(ctx, principal, c), Conflict)
	source.snapshot.Entries[1] = mcp
	source.snapshot.Entries[2].Dependencies = []RuntimeDependency{{ref("mcp"), []string{"write"}}}
	_, e = a.Resolve(ctx, principal, r)
	expectErr(t, e, Forbidden)
	source.snapshot.Entries[2] = skill
	onlySkill := r
	onlySkill.Resources = []Selection{r.Resources[1]}
	_, e = a.Resolve(ctx, principal, onlySkill)
	expectErr(t, e, Forbidden)
	source.snapshot.Entries[1].AuthorizedTools = []string{}
	_, e = a.Resolve(ctx, principal, r)
	expectErr(t, e, Forbidden)
	source.snapshot.Entries[1] = mcp
	source.snapshot.Entries[1].Dependencies = []RuntimeDependency{{ref("skill"), []string{}}}
	_, e = a.Resolve(ctx, principal, r)
	expectErr(t, e, Conflict)
	source.snapshot.Entries[1] = mcp
	empty := r
	empty.Resources = []Selection{}
	f, e = a.Resolve(ctx, principal, empty)
	if e != nil || len(f.Fences) != 1 || len(f.Resources) != 0 || len(f.Dependencies) != 0 {
		t.Fatal(f, e)
	}
}
