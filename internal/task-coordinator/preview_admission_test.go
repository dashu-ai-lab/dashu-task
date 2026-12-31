package taskcoordinator

// 本文件用表驱动 t.Run 核对预览无副作用与受理单一事务。
// 覆盖同预览重复建单、受理复核失败与摘要变化三类用例，以及预览唯一键。
// 预览只写预览事实，不建单、不预占额度；受理重新检查来源、发布、材料权限与预算。
// 根任务、尝试意图、操作、持久命令与审计意图只在同一任务域事务提交。
// 断言只证明开发线静态与隔离行为，不作联签、真实联验或生产放行证据。

import (
	"strings"
	"testing"
	"time"
)

// previewFixture 构造一份可复验的最小预览事实。
func previewFixture() (Principal, Preview) {
	return scopePrincipal(), Preview{
		Input:       Input{Kind: "TASK", Instruction: "instruction", Mode: "LOCAL"},
		InputDigest: "sha256:" + strings.Repeat("a", 64),
		Expires:     time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC),
	}
}

// TestPreviewDigestChangesWithFacts 核对摘要随事实变化，受理不得沿用旧摘要。
func TestPreviewDigestChangesWithFacts(t *testing.T) {
	p, base := previewFixture()
	base.Digest = previewDigest(p, base)
	cases := []struct {
		name   string
		change func(*Preview, *Principal)
		sameAs bool
	}{
		{"同事实同摘要", func(*Preview, *Principal) {}, true},
		{"材料输入变化", func(v *Preview, _ *Principal) { v.Input.Instruction = "other" }, false},
		{"执行模式变化", func(v *Preview, _ *Principal) { v.Input.Mode = "BACKGROUND" }, false},
		{"有效期变化", func(v *Preview, _ *Principal) { v.Expires = v.Expires.Add(time.Second) }, false},
		{"租户变化", func(_ *Preview, p *Principal) { p.Tenant = "tenant-2" }, false},
		{"泳道变化", func(_ *Preview, p *Principal) { p.Lane = "lane-2" }, false},
		{"续办变化", func(v *Preview, _ *Principal) {
			v.Continuation = &Continuation{Parent: "parent-1"}
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q, v := p, base
			tc.change(&v, &q)
			got := previewDigest(q, v)
			if (got == base.Digest) != tc.sameAs {
				t.Fatalf("摘要须绑定全部预览事实：%s != %s", got, base.Digest)
			}
			if got != previewDigest(q, v) {
				t.Fatal("同一事实必须产生规范化稳定摘要")
			}
		})
	}
}

// functionBody 取指定函数到下一函数定义之间的源码，供分层红线核对。
func functionBody(t *testing.T, file, name string) string {
	t.Helper()
	source := idempotencySource(t, file)
	start := strings.Index(source, name)
	if start < 0 {
		t.Fatalf("缺少函数 %s", name)
	}
	rest := source[start+len(name):]
	if next := strings.Index(rest, "\nfunc "); next >= 0 {
		rest = rest[:next]
	}
	return rest
}

// TestPreviewWritesOnlyFacts 核对预览不建单、不预占额度且唯一键生效。
func TestPreviewWritesOnlyFacts(t *testing.T) {
	body := functionBody(t, "service.go", "func (s *Service) preview(")
	cases := []struct {
		name string
		ban  string
	}{
		{"不建根任务", "INSERT INTO task_runtime.tasks"},
		{"不建尝试", "INSERT INTO task_runtime.attempts"},
		{"不建受理操作", "INSERT INTO task_runtime.operations"},
		{"不写持久命令", "INSERT INTO task_runtime.commands"},
		{"不预占预算", "INSERT INTO task_runtime.budget"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if strings.Contains(body, tc.ban) {
				t.Fatalf("预览不得有受理副作用：%s", tc.ban)
			}
		})
	}
	if !strings.Contains(body, "INSERT INTO task_runtime.previews") ||
		!strings.Contains(body, "ON CONFLICT DO NOTHING") {
		t.Fatal("预览须写预览事实且唯一键生效")
	}
}

// TestAdmissionSingleTransaction 核对受理复核顺序与单一事务写入集合。
func TestAdmissionSingleTransaction(t *testing.T) {
	check := functionBody(t, "service.go", "func (s *Service) acceptPreview(")
	confirm := functionBody(t, "service.go", "func (s *Service) confirmAdmission(")
	commitBody := functionBody(t, "service.go", "func (s *Service) commitAdmission(")
	cases := []struct {
		name   string
		source string
		mark   string
	}{
		{"预览串行化", check, `SELECT pg_advisory_xact_lock`},
		{"同预览唯一消费", check, `preview_digest=$4`},
		{"摘要变化拒绝", check, `inputDigest != digest(in)`},
		{"受理复核权限", confirm, `s.authorize(ctx, p, "task.create"`},
		{"受理复核配置", confirm, `s.confirm(ctx, t, p, *v.Effective)`},
		{"受理复核有效期", confirm, `!now.Before(expires)`},
		{"受理复核评估", confirm, `s.assess(ctx, p, in`},
		{"根任务", commitBody, "INSERT INTO task_runtime.tasks"},
		{"尝试意图", commitBody, "INSERT INTO task_runtime.attempts"},
		{"受理操作", commitBody, "INSERT INTO task_runtime.operations"},
		{"持久命令", commitBody, "INSERT INTO task_runtime.commands"},
		{"审计意图", commitBody, "INSERT INTO task_runtime.audit_outbox"},
		{"来源登记复核", commitBody, "RegisterTaskLoginOrigin"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(tc.source, tc.mark) {
				t.Fatalf("受理事务缺少环节：%s", tc.mark)
			}
		})
	}
	if strings.Contains(commitBody, "t.Commit()") || strings.Count(commitBody, "commit(t)") != 1 {
		t.Fatal("受理须由单一事务恰好提交一次")
	}
}

// TestPreviewAdmissionCounterexamples 核对三类用例的拒绝口径与夹具边界。
func TestPreviewAdmissionCounterexamples(t *testing.T) {
	source := idempotencySource(t, "service.go")
	cases := []struct {
		name string
		mark string
	}{
		{"同预览重复建单", "if consumed {"},
		{"受理复核失败", "return Accepted{}, authorityError(e)"},
		{"摘要变化", "return Accepted{}, Conflict"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(source, tc.mark) {
				t.Fatalf("缺少拒绝口径：%s", tc.mark)
			}
		})
	}
	// 真实事务复核需 PostgreSQL 夹具；缺夹具的用例仍登记为阻塞，不冒充通过。
	tests := idempotencySource(t, "service_test.go")
	if !strings.Contains(tests, "TASK_TEST_POSTGRES_DSN") {
		t.Fatal("缺少真实联库夹具登记")
	}
}
