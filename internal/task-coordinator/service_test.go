package taskcoordinator

import (
	"bytes"
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

var principal = Principal{"tenant", "test", "employee", "device", "main"}

func ref(n string) Ref { return Ref{n, "v1", "sha256:" + strings.Repeat("a", 64)} }
func testInput() Input {
	return Input{Kind: "OPEN_TASK", Instruction: "真实任务", Materials: []Ref{ref("material")}, Mode: "LOCAL", Base: ref("base"), Resources: []Selection{{"MCP", ref("mcp"), []string{"read"}}}}
}

type testAuthority struct {
	revoked, stale, blocked, missingFence atomic.Bool
	resolves, confirms                    atomic.Int32
}

func (a *testAuthority) Authorize(context.Context, Principal, string, string) error {
	if a.revoked.Load() {
		return Forbidden
	}
	return nil
}
func (a *testAuthority) Resolve(_ context.Context, p Principal, r ResolutionInput) (ConfigFacts, error) {
	a.resolves.Add(1)
	f := ConfigFacts{Base: r.Base, Model: ref("model"), LogicalModel: "logical", Resources: r.Resources, Dependencies: []Ref{}, Fences: []Fence{{ref("model"), "binding-model", 1}}, Engine: r.Engine, Mode: r.Mode, Project: r.Project, Environment: p.Environment, Lane: p.Lane, BindingGeneration: "generation"}
	for _, s := range r.Resources {
		f.Fences = append(f.Fences, Fence{s.Resource, "binding-" + s.Resource.ID, 2})
	}
	if a.missingFence.Load() {
		f.Fences = nil
	}
	return f, nil
}
func (a *testAuthority) Confirm(context.Context, Principal, Config) error {
	a.confirms.Add(1)
	if a.stale.Load() {
		return Conflict
	}
	return nil
}
func (a *testAuthority) Assess(_ context.Context, _ Principal, _ Input, resolve ResolveForAssessment) (Assessment, error) {
	b := Budget{"AVAILABLE", "10", "TOKEN"}
	if a.blocked.Load() {
		b.Status = "UNKNOWN"
	} else if _, err := resolve(); err != nil {
		return Assessment{}, err
	}
	return Assessment{b, []string{"LOCAL", "BACKGROUND"}, []string{}, []Issue{}, []string{"摘要"}}, nil
}
func (a *testAuthority) Authenticate(_ context.Context, c Credentials) (Principal, error) {
	if c.Bearer != "test-only" || c.Delegation != "test-delegation" || (c.Audience != "taskBff" && c.Audience != "runtimeResolver" && c.Audience != "runtimeRead") {
		return Principal{}, Unauthorized
	}
	return principal, nil
}
func expectErr(t *testing.T, e, errorWant error) {
	t.Helper()
	if !errors.Is(e, errorWant) {
		t.Fatalf("got %v want %v", e, errorWant)
	}
}

func TestMountTaskBFFRequiresFullCoordinatorAndIsolatesRoutes(t *testing.T) {
	a := &testAuthority{}
	db := new(sql.DB) // Mounting and unauthenticated requests must not touch the DB.
	partial, err := New(db, a, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	if err := partial.MountTaskBFF(mux, a); err != Invalid {
		t.Fatalf("partial coordinator: got %v, want Invalid", err)
	}
	probe := func(method, path string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		if w.Code != want {
			t.Fatalf("%s %s: got %d want %d", method, path, w.Code, want)
		}
	}
	probe("POST", "/internal/v1/tasks", 404)
	full, err := NewWithResults(db, a, time.Minute, &testLeaseAuthority{}, time.Minute, &testResults{})
	if err != nil {
		t.Fatal(err)
	}
	if err = full.MountTaskBFF(mux, a); err != nil {
		t.Fatal(err)
	}
	probe("POST", "/internal/v1/tasks", 401)
	probe("GET", "/internal/v1/tasks/task-1/events", 401)
	probe("POST", "/internal/v1/runtime-config-resolutions", 404)
	probe("GET", "/internal/v1/runtime-configs/config-1/versions/version-1", 404)
	probe("GET", "/internal/v1/tasks/task-1/attempts/attempt-1/execution-binding", 404)
}

// Opt-in cross-module check: a separate Control Plane test process calls the
// real Governance HTTP handlers against an isolated, least-privilege task DB.
func TestTaskInputValidation(t *testing.T) {
	in := testInput()
	in.Resources[0].Tools = []string{"z", "a"}
	v, e := normalize(in)
	if e != nil || v.Resources[0].Tools[0] != "a" || in.Resources[0].Tools[0] != "z" {
		t.Fatal(v, e)
	}
	in.Resources = append(in.Resources, in.Resources[0])
	_, e = normalize(in)
	expectErr(t, e, Invalid)
	in = testInput()
	in.Kind = "REQUIREMENT"
	_, e = normalize(in)
	expectErr(t, e, Invalid)
	in = testInput()
	in.Resources = nil
	_, e = normalize(in)
	expectErr(t, e, Invalid)
	in = testInput()
	in.Resources = []Selection{}
	v, e = normalize(in)
	if e != nil || v.Resources == nil || len(v.Resources) != 0 {
		t.Fatal(v, e)
	}
}

// taskTestDatabase 只创建隔离空库和测试角色，不决定使用哪份建表脚本。
func taskTestDatabase(t *testing.T) (context.Context, *sql.DB, *sql.DB, *sql.DB, string) {
	t.Helper()
	dsn := os.Getenv("TASK_TEST_POSTGRES_DSN")
	if dsn == "" || testing.Short() {
		t.Skip("set TASK_TEST_POSTGRES_DSN for isolated PostgreSQL")
	}
	cfg, e := pgx.ParseConfig(dsn)
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	t.Cleanup(cancel)
	admin := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { admin.Close() })
	suffix, e := newID()
	if e != nil {
		t.Fatal(e)
	}
	name := "task_test_" + suffix
	role := "task_role_" + suffix
	qn := pgx.Identifier{name}.Sanitize()
	qr := pgx.Identifier{role}.Sanitize()
	if _, e = admin.ExecContext(ctx, "CREATE DATABASE "+qn+" TEMPLATE template0 ENCODING 'UTF8'"); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if _, e := admin.Exec("DROP DATABASE " + qn); e != nil {
			t.Error(e)
		}
		if _, e := admin.Exec("DROP ROLE " + qr); e != nil {
			t.Error(e)
		}
	})
	if _, e = admin.ExecContext(ctx, "CREATE ROLE "+qr+" NOLOGIN NOSUPERUSER NOBYPASSRLS"); e != nil {
		t.Fatal(e)
	}
	cfg.Database = name
	owner, a, b := stdlib.OpenDB(*cfg), stdlib.OpenDB(*cfg), stdlib.OpenDB(*cfg)
	t.Cleanup(func() { a.Close(); b.Close(); owner.Close() })
	return ctx, owner, a, b, qr
}

// fixture 保留旧回归所需的分阶段状态；新库生命周期测试使用 baselineFixture。
func fixture(t *testing.T, leases bool, results ...bool) (context.Context, *sql.DB, *sql.DB, *sql.DB) {
	t.Helper()
	ctx, owner, a, b, qr := taskTestDatabase(t)
	schema, e := os.ReadFile("../../schema/001_task_runtime.sql")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = owner.ExecContext(ctx, string(schema)); e != nil {
		t.Fatal(e)
	}
	grants := []string{
		"GRANT USAGE ON SCHEMA task_runtime TO " + qr,
		"GRANT SELECT,INSERT ON ALL TABLES IN SCHEMA task_runtime TO " + qr,
	}
	if leases {
		migration, err := os.ReadFile("../../schema/002_task_claims.sql")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = owner.ExecContext(ctx, string(migration)); err != nil {
			t.Fatal(err)
		}
		grantSQL, err := os.ReadFile("../../schema/grant_task_runtime.sql")
		if err != nil {
			t.Fatal(err)
		}
		grants = []string{strings.ReplaceAll(string(grantSQL), `:"runtime_role"`, qr)}
	}
	if len(results) > 0 && results[0] {
		if !leases {
			t.Fatal("results require claims migration")
		}
		migration, err := os.ReadFile("../../schema/003_task_results.sql")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = owner.ExecContext(ctx, string(migration)); err != nil {
			t.Fatal(err)
		}
		grantSQL, err := os.ReadFile("../../schema/grant_task_results.sql")
		if err != nil {
			t.Fatal(err)
		}
		grants = append(grants, strings.ReplaceAll(string(grantSQL), `:"runtime_role"`, qr))
	}
	listMigration, e := os.ReadFile("../../schema/005_task_list_cursors.sql")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = owner.ExecContext(ctx, string(listMigration)); e != nil {
		t.Fatal(e)
	}
	listGrant, e := os.ReadFile("../../schema/grant_task_list_cursors.sql")
	if e != nil {
		t.Fatal(e)
	}
	grants = append(grants, strings.ReplaceAll(string(listGrant), `:"runtime_role"`, qr))
	for _, q := range grants {
		if _, e = owner.ExecContext(ctx, q); e != nil {
			t.Fatal(e)
		}
	}
	setTaskTestRole(t, ctx, qr, a, b)
	return ctx, owner, a, b
}

// baselineFixture 与新库安装使用同一份 SQL，测试进程不代替生产部署。
func baselineFixture(t *testing.T, grants ...string) (context.Context, *sql.DB, *sql.DB, *sql.DB) {
	t.Helper()
	ctx, owner, a, b, qr := taskTestDatabase(t)
	files := append([]string{"schema.sql"}, grants...)
	for _, file := range files {
		raw, err := os.ReadFile(testDatabaseSQL("task-runtime", file))
		if err != nil {
			t.Fatal(err)
		}
		query := strings.ReplaceAll(string(raw), `:"runtime_role"`, qr)
		if _, err = owner.ExecContext(ctx, query); err != nil {
			t.Fatalf("执行空库配置 %s: %v", file, err)
		}
	}
	setTaskTestRole(t, ctx, qr, a, b)
	return ctx, owner, a, b
}

// 统一入口按 <工程标识>/<逻辑库> 两级组织，与 database/check_layout.py 的 SERVICES 归属表一致。
var databaseServices = map[string]string{
	"directory-delivery":   "dashu-identity",
	"execution-bounds":     "model-gateway-adapter",
	"gateway-dispatch":     "model-gateway-adapter",
	"identity":             "dashu-identity",
	"material-authority":   "dashu-task",
	"metering":             "dashu-metering",
	"resource-catalog":     "dashu-resource",
	"resource-release":     "dashu-resource",
	"task-runtime":         "dashu-task",
	"task-tariff":          "dashu-metering",
	"workflow-checkpoints": "dashu-workflow-engine",
	"workflow-definition":  "dashu-workflow-definition",
	"workflow-execution":   "dashu-workflow-engine",
}

// 独立检出服务仓时，可显式提供统一数据库目录；完整工作区直接解析相对路径。
func testDatabaseSQL(group, file string) string {
	root := os.Getenv("TASK_TEST_DATABASE_DIR")
	if root == "" {
		root = "../../../../database"
	}
	if service, ok := databaseServices[group]; ok {
		return filepath.Join(root, service, group, file)
	}
	return filepath.Join(root, group, file)
}

func setTaskTestRole(t *testing.T, ctx context.Context, qr string, a, b *sql.DB) {
	t.Helper()
	for _, db := range []*sql.DB{a, b} {
		db.SetMaxOpenConns(1)
		if _, err := db.ExecContext(ctx, "SET ROLE "+qr); err != nil {
			t.Fatal(err)
		}
	}
	var x, y int
	if err := a.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&x); err != nil {
		t.Fatal(err)
	}
	if err := b.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&y); err != nil || x == y {
		t.Fatal(x, y, err)
	}
}

type replayChildInput struct {
	Database, Role, Key string
	Submission          Submit
	Receipt             Accepted
}

func TestTaskReceiptInFreshProcess(t *testing.T) {
	args := os.Getenv("TASK_REPLAY_CHILD")
	if args == "" {
		t.Skip("helper is invoked by TestPostgresTaskAcceptance")
	}
	var in replayChildInput
	if err := json.Unmarshal([]byte(args), &in); err != nil || !strings.HasPrefix(in.Database, "task_test_") || !strings.HasPrefix(in.Role, "task_role_") {
		t.Fatal("invalid isolated replay fixture")
	}
	dsn := os.Getenv("TASK_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Fatal("missing isolated replay database")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid replay database config")
	}
	cfg.Database = in.Database
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err = db.ExecContext(ctx, "SET ROLE "+pgx.Identifier{in.Role}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	auth := &testAuthority{}
	auth.stale.Store(true)
	auth.blocked.Store(true)
	s, err := New(db, auth, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.Start(ctx, principal, in.Key, in.Submission)
	if err != nil || r != in.Receipt || auth.confirms.Load() != 0 {
		t.Fatal("original receipt changed or prior command was reevaluated", r, err)
	}
	op, err := s.GetOperation(ctx, principal, r.Operation)
	if err != nil || op.ID != r.Operation || op.Task != r.Task || op.Status != "QUEUED" {
		t.Fatal("operation receipt not recovered", op, err)
	}
}

type taskListAuthority struct {
	*testAuthority
	deny string
	down bool
}

func (a *taskListAuthority) Authorize(ctx context.Context, p Principal, action, object string) error {
	if action == "task.read" && a.down {
		return PolicyDown
	}
	if action == "task.read" && a.deny == object {
		return Forbidden
	}
	return a.testAuthority.Authorize(ctx, p, action, object)
}

// 将联签候选 SQL 应用到测试临时库，现行数据库基线不变。
func TestPostgresContinuationWire(t *testing.T) {
	ctx, owner, db, _ := baselineFixture(t, "grants/grant_task_runtime.sql", "grants/grant_task_results.sql")
	auth, proof := &testAuthority{}, &testResults{}
	base, err := NewWithResults(db, auth, time.Minute, &testLeaseAuthority{}, time.Minute, proof)
	if err != nil {
		t.Fatal(err)
	}
	parent := completedContinuationParent(t, ctx, base)
	// 先用现行约束留下普通建单记录，再验证候选变更兼容已有数据。
	applyContinuationAuditCandidate(t, ctx, owner)
	pilot, err := base.WithContinuationPilot()
	if err != nil || base.continuationPilot {
		t.Fatal("试点不能改变默认服务", err)
	}
	mux := http.NewServeMux()
	if err = pilot.MountTaskBFF(mux, auth); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	key := "test-key-000000-j1"
	if os.Getenv("J1_DESKTOP_NATIVE_BIN") != "" {
		// 端到端夹具使用可复查的 UUID；实际客户端不覆盖 UUID 生成器。
		key = "7b377a76-b065-4820-8c20-870ec847517e"
	}
	cmd := exec.CommandContext(ctx, "go", "test", "./internal/transport/httpapi", "-run",
		"^TestContinuationPilotWire$", "-v", "-count=1")
	cmd.Dir = "../../../../access/dashu-control-plane"
	cmd.Env = append(os.Environ(), "J1_FIXTURE_ORIGIN="+srv.URL, "J1_FIXTURE_CA="+string(ca),
		"J1_FIXTURE_PARENT="+parent.ID, "J1_FIXTURE_KEY="+key)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("续改跨服务验收失败: %v\n%s", err, out)
	}
	t.Log(string(out))
	// 通过新根的预览外键回查原版本，确认原键重放未重复写入或覆盖父任务。
	var n int
	var raw []byte
	err = owner.QueryRowContext(ctx, `SELECT count(*) FROM task_runtime.tasks`).Scan(&n)
	if err != nil || n != 2 {
		t.Fatal("新根数量错误", n, err)
	}
	err = owner.QueryRowContext(ctx, `SELECT p.body FROM task_runtime.tasks t
		JOIN task_runtime.previews p ON (t.tenant,t.environment,t.employee,t.preview_digest)=
		(p.tenant,p.environment,p.employee,p.digest) WHERE t.id<>$1`, parent.ID).Scan(&raw)
	var v Preview
	if err != nil || json.Unmarshal(raw, &v) != nil || v.Continuation == nil ||
		v.Continuation.Parent != parent.ID || digest(v.Continuation.Artifacts) != digest(parent.Artifacts) {
		t.Fatal("续改来源绑定错误", err)
	}
	auditCases := []struct{ action string }{{"task.create"}, {"task.continue"}}
	for _, tc := range auditCases {
		t.Run(tc.action, func(t *testing.T) {
			var count int
			err := owner.QueryRowContext(ctx, `SELECT count(*) FROM task_runtime.audit_outbox
				WHERE action=$1`, tc.action).Scan(&count)
			if err != nil || count != 1 {
				t.Fatal("审计意图数量错误", count, err)
			}
		})
	}
	current, err := base.GetTask(ctx, principal, parent.ID)
	if err != nil || digest(current) != digest(parent) {
		t.Fatal("父任务历史被修改", err)
	}
	// 即使已有原回执，也必须重新检查原成果的当前权限。
	proof.denyArtifacts.Store(true)
	_, err = pilot.accept(ctx, principal, key, Submit{v.Input, v.Digest},
		Credentials{}, v.Continuation)
	expectErr(t, err, Forbidden)
	proof.denyArtifacts.Store(false)
	recovered, err := pilot.accept(ctx, principal, key, Submit{v.Input, v.Digest},
		Credentials{}, v.Continuation)
	if err != nil || recovered.Task == parent.ID {
		t.Fatal("恢复原回执失败", err)
	}
}

// 直接执行评审用的同一份 SQL，避免测试内联约束与候选脚本漂移。
func applyContinuationAuditCandidate(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	path := testDatabaseSQL("candidate/audit", "task_continuation_outbox.sql")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, string(raw)); err != nil {
		t.Fatal(err)
	}
}

// 通过实际受理、领取、启动和结果接纳生成父任务，不直接伪造终态。
func completedContinuationParent(t *testing.T, ctx context.Context, s *Service) Task {
	t.Helper()
	input := testInput()
	v, err := s.Preview(ctx, principal, input)
	if err != nil {
		t.Fatal(err)
	}
	accepted, err := s.Start(ctx, principal, "j1-parent-start-001", Submit{input, v.Digest})
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.GetTask(ctx, principal, accepted.Task)
	if err != nil {
		t.Fatal(err)
	}
	claim, err := s.ClaimLocal(ctx, principal, "j1-parent-claim-001", task.ID, task.Attempt)
	if err != nil {
		t.Fatal(err)
	}
	event := ClaimEvent{"started", claim.Epoch, 1, "STARTED", "开始处理"}
	if _, err = s.RecordEvent(ctx, principal, "j1-parent-event-001", task.ID, claim.ID, event); err != nil {
		t.Fatal(err)
	}
	result := Result{Epoch: claim.Epoch, Outcome: "SUCCEEDED", Artifacts: []Ref{ref("artifact")}}
	parent, err := s.Complete(ctx, principal, "j1-parent-result-001", task.ID, claim.ID, result)
	if err != nil || parent.Status != "SUCCEEDED" {
		t.Fatal("未接纳父任务成果", err)
	}
	return parent
}

func TestPostgresTaskPanelList(t *testing.T) {
	ctx, owner, db, otherDB := fixture(t, false)
	a := &taskListAuthority{testAuthority: &testAuthority{}}
	s, _ := New(db, a, time.Minute)
	other, _ := New(otherDB, a, time.Minute)
	in := testInput()
	in.Project = "panel-project"
	otherEmployee := principal
	otherEmployee.Employee = "other-employee"
	start := func(p Principal, key string) string {
		t.Helper()
		in.Instruction = key
		preview, e := s.Preview(ctx, p, in)
		if e != nil {
			t.Fatal(e)
		}
		v, e := s.Start(ctx, p, key, Submit{in, preview.Digest})
		if e != nil {
			t.Fatal(e)
		}
		return v.Task
	}
	one := start(principal, "panel-list-first-0001")
	two := start(principal, "panel-list-second-0001")
	start(otherEmployee, "panel-list-another-user")
	f := TaskFilter{Project: in.Project, Status: "QUEUED", Kind: "OPEN_TASK", Limit: 1}
	first, e := s.ListTasks(ctx, principal, f)
	if e != nil || len(first.Items) != 1 || first.Next == nil {
		t.Fatal(first, e)
	}
	f.Cursor = *first.Next
	second, e := other.ListTasks(ctx, principal, f)
	if e != nil || len(second.Items) != 1 || second.Next != nil {
		t.Fatal(second, e)
	}
	got := map[string]bool{first.Items[0].ID: true, second.Items[0].ID: true}
	if !got[one] || !got[two] {
		t.Fatal(got)
	}
	if _, e = other.ListTasks(ctx, otherEmployee, f); !errors.Is(e, Invalid) {
		t.Fatal("cross-employee cursor", e)
	}
	otherDevice := principal
	otherDevice.Device = "other-device"
	if _, e = other.ListTasks(ctx, otherDevice, f); !errors.Is(e, Invalid) {
		t.Fatal("cross-device cursor", e)
	}
	a.deny = second.Items[0].ID
	page, e := other.ListTasks(ctx, principal, f)
	if e != nil || len(page.Items) != 0 || page.Items == nil || page.Next != nil {
		t.Fatal("revoked task leaked", page, e)
	}
	a.down = true
	if _, e = other.ListTasks(ctx, principal, f); !errors.Is(e, PolicyDown) {
		t.Fatal("authority failure was hidden", e)
	}
	a.down = false
	if _, e = owner.ExecContext(ctx, `UPDATE task_runtime.task_list_cursors SET expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, f.Cursor); e != nil {
		t.Fatal(e)
	}
	if _, e = other.ListTasks(ctx, principal, f); !errors.Is(e, Invalid) {
		t.Fatal("expired cursor reused", e)
	}
}

func TestPostgresProtectedTaskList(t *testing.T) {
	ctx, owner, writerDB, _ := fixture(t, true, true)
	for _, name := range []string{"011_task_read_authority.sql", "grant_task_list_reader.sql"} {
		migration, err := os.ReadFile("../../schema/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if name == "011_task_read_authority.sql" {
			if _, err := owner.ExecContext(ctx, string(migration)); err != nil {
				t.Fatal(err)
			}
			continue
		}
		cfg, err := pgx.ParseConfig(os.Getenv("TASK_TEST_POSTGRES_DSN"))
		if err != nil {
			t.Fatal(err)
		}
		if err := owner.QueryRowContext(ctx, `SELECT current_database()`).Scan(&cfg.Database); err != nil {
			t.Fatal(err)
		}
		role := pgx.Identifier{"reader_" + cfg.Database}.Sanitize()
		if _, err := owner.ExecContext(ctx, `CREATE ROLE `+role+` NOLOGIN NOSUPERUSER NOBYPASSRLS`); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := owner.Exec(`DROP OWNED BY ` + role + `; DROP ROLE ` + role); err != nil {
				t.Error(err)
			}
		})
		if _, err := owner.ExecContext(ctx, strings.ReplaceAll(string(migration), `:"runtime_role"`, role)); err != nil {
			t.Fatal(err)
		}
		open := func() *sql.DB {
			db := stdlib.OpenDB(*cfg)
			t.Cleanup(func() { _ = db.Close() })
			db.SetMaxOpenConns(1)
			if _, err := db.ExecContext(ctx, `SET ROLE `+role); err != nil {
				t.Fatal(err)
			}
			return db
		}
		store, grants := open(), open()
		reader, err := NewTaskListReader(store, grants)
		if err != nil {
			t.Fatal(err)
		}
		if err := reader.CheckTaskListReady(ctx); err != nil {
			t.Fatalf("scoped reader should be ready: %v", err)
		}
		for _, privilege := range []struct{ op, table string }{{"SELECT", "task_read_grants"}, {"INSERT", "task_list_cursors"}} {
			if _, err := owner.ExecContext(ctx, `REVOKE `+privilege.op+` ON task_runtime.`+privilege.table+` FROM `+role); err != nil {
				t.Fatal(err)
			}
			expectErr(t, reader.CheckTaskListReady(ctx), PolicyDown)
			if _, err := owner.ExecContext(ctx, `GRANT `+privilege.op+` ON task_runtime.`+privilege.table+` TO `+role); err != nil {
				t.Fatal(err)
			}
		}
		if err := reader.CheckTaskListReady(ctx); err != nil {
			t.Fatalf("readiness should recover after restoring scoped grants: %v", err)
		}
		writer, err := NewWithResults(writerDB, &testAuthority{}, time.Minute, &testLeaseAuthority{}, time.Minute, &testResults{})
		if err != nil {
			t.Fatal(err)
		}
		start := func(p Principal, key string) string {
			in := testInput()
			in.Instruction = key
			preview, err := writer.Preview(ctx, p, in)
			if err != nil {
				t.Fatal(err)
			}
			r, err := writer.Start(ctx, p, key, Submit{in, preview.Digest})
			if err != nil {
				t.Fatal(err)
			}
			return r.Task
		}
		grant := func(action, object string) {
			if _, err := owner.ExecContext(ctx, `INSERT INTO task_runtime.task_read_grants
			 (tenant,environment,employee,lane,action,object_ref,source_ref,expires_at)
			 VALUES ($1,$2,$3,$4,$5,$6,'isolated-policy-fixture',now()+interval '1 minute')`,
				principal.Tenant, principal.Environment, principal.Employee, principal.Lane, action, object); err != nil {
				t.Fatal(err)
			}
		}
		one := start(principal, "protected-task-0001")
		two := start(principal, "protected-task-0002")
		otherLane := principal
		otherLane.Lane = "other-lane"
		unreadable := start(otherLane, "protected-task-0003")
		filter := TaskFilter{Limit: 1}
		_, err = reader.ListTasks(ctx, principal, filter)
		expectErr(t, err, Forbidden)
		grant("task.list", "")
		page, err := reader.ListTasks(ctx, principal, filter)
		if err != nil || page.Items == nil || len(page.Items) != 0 {
			t.Fatal(page, err)
		}
		for _, task := range []string{one, two, unreadable} {
			grant("task.read", task)
		}
		// Persist a result through the real task transitions on the test DB.
		// List grants must still expose the task summary, not the artifact.
		v, err := writer.GetTask(ctx, principal, one)
		if err != nil {
			t.Fatal(err)
		}
		c, err := writer.ClaimLocal(ctx, principal, "protected-task-claim-1", one, v.Attempt)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := writer.RecordEvent(ctx, principal, "protected-task-start-1", one, c.ID, ClaimEvent{"started", c.Epoch, 1, "STARTED", "测试"}); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Complete(ctx, principal, "protected-task-result-1", one, c.ID, Result{Epoch: c.Epoch, Outcome: "SUCCEEDED", Artifacts: []Ref{ref("private-output")}}); err != nil {
			t.Fatal(err)
		}
		withResult, err := reader.ListTasks(ctx, principal, TaskFilter{Limit: 2})
		if err != nil || len(withResult.Items) != 2 {
			t.Fatalf("summary for tasks with stored results: rows=%d err=%v", len(withResult.Items), err)
		}
		for _, row := range withResult.Items {
			if row.Artifacts == nil || len(row.Artifacts) != 0 {
				t.Fatal("list-only authority must not expose stored artifact references")
			}
		}
		page, err = reader.ListTasks(ctx, principal, filter)
		if err != nil || len(page.Items) != 1 || page.Next == nil || page.Items[0].ID == unreadable {
			t.Fatal(page, err)
		}
		remaining := one
		if page.Items[0].ID == one {
			remaining = two
		}
		filter.Cursor = *page.Next
		if _, err := store.ExecContext(ctx, `UPDATE task_runtime.task_read_grants SET revoked_at=now()`); err == nil {
			t.Fatal("reader can revoke grants")
		}
		if _, err := owner.ExecContext(ctx, `UPDATE task_runtime.task_read_grants SET revoked_at=clock_timestamp() WHERE object_ref=$1`, remaining); err != nil {
			t.Fatal(err)
		}
		page, err = reader.ListTasks(ctx, principal, filter)
		if err != nil || len(page.Items) != 0 || page.Next != nil {
			t.Fatal("revoked or other-lane row leaked", page, err)
		}
		mux := http.NewServeMux()
		if err := reader.MountTaskList(mux, &testAuthority{}); err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/internal/v1/tasks", nil))
		if w.Code != http.StatusMethodNotAllowed {
			t.Fatalf("write route enabled: %d", w.Code)
		}
	}
}

type materialAdmissionAssessment struct {
	InputAuthority
	pricing *assessmentFixture
}

func (a materialAdmissionAssessment) Estimate(ctx context.Context, p Principal, in Input, c ConfigFacts) (PriceEstimate, error) {
	return a.pricing.Estimate(ctx, p, in, c)
}

type materialAdmissionAuthority struct {
	*testAuthority
	policy *LiveTaskPolicy
}

func (a materialAdmissionAuthority) Assess(ctx context.Context, p Principal, in Input, resolve ResolveForAssessment) (Assessment, error) {
	return a.policy.Assess(ctx, p, in, resolve)
}

type materialAdmissionOrigin struct{ calls int }

func (o *materialAdmissionOrigin) RegisterTaskLoginOrigin(context.Context, Principal, Credentials, string) error {
	o.calls++
	return nil
}

// materialTestStores 使用两个真实登录角色，而非管理员 SET ROLE 模拟业务身份。
// 发布和读取权限均来自正式迁移；临时数据库和角色只属于本轮测试。
func materialTestStores(t *testing.T, ctx context.Context, owner *sql.DB) (*sql.DB, *sql.DB, *sql.DB) {
	t.Helper()
	cfg, err := pgx.ParseConfig(os.Getenv("TASK_TEST_POSTGRES_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	suffix, err := newID()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Database = "material_test_" + suffix
	dbName := pgx.Identifier{cfg.Database}.Sanitize()
	if _, err := owner.ExecContext(ctx, "CREATE DATABASE "+dbName); err != nil {
		t.Fatal(err)
	}
	var enrolled []string
	t.Cleanup(func() {
		if _, err := owner.Exec("DROP DATABASE " + dbName); err != nil {
			t.Error(err)
		}
		for _, role := range enrolled {
			if _, err := owner.Exec("DROP ROLE " + role); err != nil {
				t.Error(err)
			}
		}
	})
	admin := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = admin.Close() })
	openRole := func(name string) *sql.DB {
		password, err := newID()
		if err != nil {
			t.Fatal(err)
		}
		role := pgx.Identifier{name}.Sanitize()
		q := "CREATE ROLE " + role + " LOGIN NOSUPERUSER NOBYPASSRLS PASSWORD '" + password + "'"
		if _, err := owner.ExecContext(ctx, q); err != nil {
			t.Fatal("无法创建隔离材料测试角色")
		}
		enrolled = append(enrolled, role)
		login := cfg.Copy()
		login.User, login.Password = name, password
		db := stdlib.OpenDB(*login)
		t.Cleanup(func() { _ = db.Close() })
		return db
	}
	readerName, publisherName := "mat_read_"+suffix, "mat_source_"+suffix
	reader, publisher := openRole(readerName), openRole(publisherName)
	applyMaterialTestGrants(t, ctx, cfg, readerName, publisherName)
	return admin, publisher, reader
}

// psql 执行真实登记脚本，继承隔离测试连接；密码只在子进程环境中传递。
func applyMaterialTestGrants(t *testing.T, ctx context.Context, cfg *pgx.ConnConfig, reader, publisher string) {
	t.Helper()
	for _, file := range []string{"schema.sql", "grants/grant_task_material_reader.sql",
		"grants/grant_task_material_source.sql"} {
		cmd := exec.CommandContext(ctx, "psql", "-X", "-w", "-v", "ON_ERROR_STOP=1",
			"-h", cfg.Host, "-p", fmt.Sprint(cfg.Port), "-U", cfg.User, "-d", cfg.Database,
			"-v", "runtime_role="+reader, "-v", "publisher_role="+publisher,
			"-v", "publisher_tenant="+principal.Tenant,
			"-v", "publisher_environment="+principal.Environment,
			"-v", "publisher_lane="+principal.Lane, "-v", "publisher_source=isolated-acl-fixture",
			"-f", testDatabaseSQL("material-authority", file))
		cmd.Env = append(os.Environ(), "PGPASSWORD="+cfg.Password)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("材料授权库空库配置 %s 失败: %v\n%s", file, err, output)
		}
	}
}

// 发布者必须在事务中声明租户，受正式 RLS 策略约束。
func materialTestWrite(ctx context.Context, publisher *sql.DB, q string, args ...any) error {
	tx, err := publisher.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	const scope = `SELECT set_config('control_plane.tenant_id',$1,true)`
	if _, err := tx.ExecContext(ctx, scope, principal.Tenant); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, q, args...); err != nil {
		return err
	}
	return tx.Commit()
}

// materialTestPublish 返回源拥有者生成的授权 ID；撤权只定位原授权，不读取材料正文。
func materialTestPublish(ctx context.Context, publisher *sql.DB, project string, material Ref) (string, error) {
	tx, err := publisher.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	const scope = `SELECT set_config('control_plane.tenant_id',$1,true)`
	if _, err := tx.ExecContext(ctx, scope, principal.Tenant); err != nil {
		return "", err
	}
	const publish = `INSERT INTO task_material.access_facts
	 (tenant,environment,employee,lane,project_ref,material_id,version_id,digest,source_ref,expires_at)
	 VALUES($1,$2,$3,$4,$5,$6,$7,$8,'isolated-acl-fixture',now()+interval '1 minute') RETURNING grant_id`
	var grant string
	if err := tx.QueryRowContext(ctx, publish, principal.Tenant, principal.Environment, principal.Employee,
		principal.Lane, project, material.ID, material.Version, material.Digest).Scan(&grant); err != nil {
		return "", err
	}
	return grant, tx.Commit()
}

func TestMaterialReaderMissingConnection(t *testing.T) {
	for _, tc := range []struct {
		name   string
		reader *PostgresTaskMaterials
	}{
		{"未装配", nil}, {"缺数据库", &PostgresTaskMaterials{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tc.reader.CheckMaterials(context.Background(), principal, "", []Ref{}); err != PolicyDown {
				t.Fatalf("未装配的材料权威不得返回成功: %v", err)
			}
		})
	}
}

func TestPostgresMaterialWithdrawalBlocksAdmission(t *testing.T) {
	ctx, owner, taskDB, _ := fixture(t, false)
	admin, publisher, reader := materialTestStores(t, ctx, owner)
	for _, nonReader := range []*sql.DB{admin, publisher} {
		if _, err := NewPostgresTaskMaterials(ctx, nonReader); err != PolicyDown {
			t.Fatalf("非读角色未拒绝: %v", err)
		}
	}
	materials, err := NewPostgresTaskMaterials(ctx, reader)
	if err != nil {
		t.Fatal(err)
	}
	in := testInput()
	in.Project, in.Mode, in.Resources = "project", "BACKGROUND", []Selection{}
	material := in.Materials[0]
	grant, err := materialTestPublish(ctx, publisher, in.Project, material)
	if err != nil {
		t.Fatal(err)
	}
	assertMaterialVersionScope(t, ctx, materials, in.Project, material)
	facts := &assessmentFixture{f: AssessmentFacts{
		Modes: []string{"BACKGROUND"}, Missing: []string{}, Outputs: []string{},
		Issues: []Issue{}, Unit: "TOKEN", Groups: []string{},
	},
		pricing: func(c ConfigFacts) (PriceEstimate, error) {
			return PriceEstimate{"TOKEN", []FenceQuote{{c.Fences[0], "10"}}}, nil
		}}
	preflight, err := NewTaskInputPreflight(facts, materials)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := NewLiveTaskPolicy(materialAdmissionAssessment{preflight, facts}, &budgetFixture{status: "AVAILABLE"})
	if err != nil {
		t.Fatal(err)
	}
	authority := materialAdmissionAuthority{&testAuthority{}, policy}
	service, err := New(taskDB, authority, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	origins := &materialAdmissionOrigin{}
	service, err = service.WithTaskLoginOrigins(origins)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := service.Preview(ctx, principal, in)
	if err != nil || preview.Effective == nil || !allowed(preview.Assessment, in.Mode) {
		t.Fatalf("authorized preview did not pass: %+v %v", preview, err)
	}
	const forbiddenWrite = `UPDATE task_material.access_facts SET withdrawn_at=clock_timestamp()`
	if err := materialTestWrite(ctx, reader, forbiddenWrite); err == nil {
		t.Fatal("reader can revoke its own access facts")
	}
	const withdraw = `UPDATE task_material.access_facts SET withdrawn_at=clock_timestamp() WHERE grant_id=$1`
	if err := materialTestWrite(ctx, publisher, withdraw, grant); err != nil {
		t.Fatal(err)
	}
	decisions, err := materials.CheckMaterials(ctx, principal, in.Project, []Ref{material})
	if err != nil || len(decisions) != 1 || decisions[0].Visible {
		t.Fatalf("撤回后仍可见: %v %v", decisions, err)
	}
	credentials := Credentials{Bearer: "fixture", Delegation: "fixture", Audience: taskBFFAudience}
	_, err = service.start(ctx, principal, "test-material-withdrawn-0001", Submit{in, preview.Digest}, credentials)
	expectErr(t, err, Conflict)
	assertNoMaterialAdmissionEffects(t, ctx, owner, origins)
	const restore = `UPDATE task_material.access_facts SET withdrawn_at=NULL WHERE grant_id=$1`
	if err := materialTestWrite(ctx, publisher, restore, grant); err == nil {
		t.Fatal("withdrawn grant reactivated")
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := materials.CheckMaterials(ctx, principal, in.Project, []Ref{material}); err != PolicyDown {
		t.Fatalf("材料数据库不可用应返回 PolicyDown: %v", err)
	}
}

func assertMaterialVersionScope(
	t *testing.T, ctx context.Context, materials *PostgresTaskMaterials, project string, material Ref,
) {
	t.Helper()
	wrongVersion, wrongDigest := material, material
	wrongVersion.Version = "wrong-version"
	wrongDigest.Digest = "sha256:" + strings.Repeat("b", 64)
	refs := []Ref{wrongVersion, material, wrongDigest}
	decisions, err := materials.CheckMaterials(ctx, principal, project, refs)
	if err != nil || len(decisions) != len(refs) {
		t.Fatal(decisions, err)
	}
	for _, d := range decisions {
		if d.Visible != (d.Ref == material) {
			t.Fatal("unexpected material decision", d)
		}
	}
	otherTenant, otherEmployee, otherEnv, otherLane := principal, principal, principal, principal
	otherTenant.Tenant, otherEmployee.Employee = "other-tenant", "other-employee"
	otherEnv.Environment, otherLane.Lane = "other-environment", "other-lane"
	for _, tc := range []struct {
		name    string
		p       Principal
		project string
	}{
		{"其他项目", principal, "other-project"}, {"个人范围", principal, ""},
		{"其他租户", otherTenant, project}, {"其他员工", otherEmployee, project},
		{"其他环境", otherEnv, project}, {"其他通道", otherLane, project},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, err := materials.CheckMaterials(ctx, tc.p, tc.project, []Ref{material})
			if err != nil || len(v) != 1 || v[0].Visible {
				t.Fatal("wrong scope matched", v, err)
			}
		})
	}
}

func assertNoMaterialAdmissionEffects(
	t *testing.T, ctx context.Context, owner *sql.DB, origins *materialAdmissionOrigin,
) {
	t.Helper()
	var tasks, operations, commands int
	const q = `SELECT (SELECT count(*) FROM task_runtime.tasks),
	 (SELECT count(*) FROM task_runtime.operations), (SELECT count(*) FROM task_runtime.commands)`
	err := owner.QueryRowContext(ctx, q).Scan(&tasks, &operations, &commands)
	if err != nil || tasks != 0 || operations != 0 || commands != 0 || origins.calls != 0 {
		t.Fatalf("撤权后产生副作用: tasks=%d operations=%d commands=%d origin=%d err=%v",
			tasks, operations, commands, origins.calls, err)
	}
}

func TestTaskOriginReplyMustMatch(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		want   error
	}{
		{200, `{"code":0,"message":"success","data":{"task_id":"task-1"}}`, nil},
		{200, `{"code":0,"message":"success","data":{"task_id":"task-2"}}`, PolicyDown},
		{200, `{"code":0,"message":"success","data":{"task_id":"task-2","task_id":"task-1"}}`, PolicyDown},
		{200, `{"code":null,"message":"success","data":{"task_id":"task-1"}}`, PolicyDown},
		{403, `{"code":403001,"message":"denied","data":null}`, Forbidden},
	} {
		r := httptest.NewRecorder()
		r.Header().Set("Content-Type", "application/json")
		r.Header().Set("Cache-Control", "no-store")
		r.WriteHeader(tc.status)
		r.Body.WriteString(tc.body)
		res := r.Result()
		if err := readTaskOriginResponse(res, "task-1"); err != tc.want {
			t.Errorf("status %d, reply %s: %v, want %v", tc.status, tc.body, err, tc.want)
		}
		res.Body.Close()
	}
}

func TestPostgresTaskOriginAdmission(t *testing.T) {
	ctx, owner, db, _ := fixture(t, false)
	base, err := New(db, &testAuthority{}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	count := func(table string, want int) {
		t.Helper()
		var n int
		if err := owner.QueryRowContext(ctx, "SELECT count(*) FROM task_runtime."+table).Scan(&n); err != nil || n != want {
			t.Fatalf("%s visible=%d want=%d err=%v", table, n, want, err)
		}
	}
	credential := Credentials{Bearer: strings.Repeat("A", 43), Delegation: "test-delegation", Audience: taskBFFAudience}
	var calls atomic.Int32
	registered := make(chan string, 3)
	peer, pool, _ := workerRuntimeTestCertificate(t)
	identity := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if r.Method != http.MethodPost || r.URL.Path != "/internal/v1/identity/task-login-origins" ||
			r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || json.NewDecoder(r.Body).Decode(&body) != nil ||
			body["tenant_id"] != principal.Tenant || body["environment_ref"] != principal.Environment ||
			body["employee_id"] != principal.Employee || body["audience"] != credential.Audience ||
			body["service_token"] != credential.Bearer || body["delegation"] != credential.Delegation || !id(body["task_id"]) {
			t.Error("unexpected task origin registration request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		attempt := calls.Add(1)
		if attempt > 3 {
			t.Error("unexpected registration after acceptance")
			w.WriteHeader(http.StatusConflict)
			return
		}
		var visible int
		if err := owner.QueryRowContext(r.Context(), `SELECT count(*) FROM task_runtime.tasks`).Scan(&visible); err != nil || visible != 0 {
			t.Errorf("pre-ack task count = %d, err = %v", visible, err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		registered <- body["task_id"]
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if attempt == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"code":503002,"message":"unavailable","data":null}`))
			return
		}
		task := body["task_id"]
		if attempt == 2 {
			task += "-mismatch"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "message": "success", "data": map[string]string{"task_id": task}})
	}))
	identity.TLS = &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool}
	identity.StartTLS()
	defer identity.Close()
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: identity.Certificate().Raw})
	client, err := NewPilotIdentity(identity.URL, principal.Tenant, principal.Environment, principal.Lane, ca, peer)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	managed, err := base.WithTaskLoginOrigins(client)
	if err != nil {
		t.Fatal(err)
	}
	in := testInput()
	in.Mode = "BACKGROUND"
	v, err := managed.Preview(ctx, principal, in)
	if err != nil || v.Effective == nil {
		t.Fatal(v, err)
	}
	sub, key := Submit{in, v.Digest}, "origin-admission-0001"
	if _, err := managed.Start(ctx, principal, key, sub); err != Unauthorized {
		t.Fatalf("managed direct submit without credentials: %v", err)
	}
	for _, reason := range []string{"identity unavailable", "acknowledgment mismatch"} {
		if _, err := managed.start(ctx, principal, key, sub, credential); err != PolicyDown {
			t.Fatalf("%s did not fail closed: %v", reason, err)
		}
		for _, table := range []string{"tasks", "attempts", "commands", "operations", "audit_outbox"} {
			count(table, 0)
		}
	}
	accepted, err := managed.start(ctx, principal, key, sub, credential)
	if err != nil || calls.Load() != 3 || len(registered) != 3 {
		t.Fatalf("registration retry: %v %v", accepted, err)
	}
	first, second, third := <-registered, <-registered, <-registered
	if accepted.Task != third || first == second || first == third || second == third {
		t.Fatalf("unexpected registration references: %q, %q, %q, accepted %q", first, second, third, accepted.Task)
	}
	for _, table := range []string{"tasks", "attempts", "operations"} {
		count(table, 1)
	}
	replay, err := managed.start(ctx, principal, key, sub, credential)
	if err != nil || replay != accepted || calls.Load() != 3 {
		t.Fatalf("replay changed origin: %v %v", replay, err)
	}
}

func TestPostgresTaskAcceptance(t *testing.T) {
	ctx, owner, db1, db2 := fixture(t, false)
	auth := &testAuthority{}
	s, _ := New(db1, auth, time.Minute)
	other, _ := New(db2, auth, time.Minute)
	in := testInput()
	preview := func() Preview {
		t.Helper()
		v, e := s.Preview(ctx, principal, in)
		if e != nil || v.Effective == nil {
			t.Fatal(v, e)
		}
		return v
	}
	count := func(table string, want int) {
		t.Helper()
		var n int
		if e := owner.QueryRowContext(ctx, "SELECT count(*) FROM task_runtime."+table).Scan(&n); e != nil || n != want {
			t.Fatalf("%s: %d want %d, %v", table, n, want, e)
		}
	}
	v := preview()
	count("tasks", 0)
	count("operations", 0)
	c, e := s.ConfirmConfig(ctx, principal, *v.Effective)
	if e != nil || c.Ref != *v.Effective {
		t.Fatal(c, e)
	}
	sub := Submit{in, v.Digest}
	key := "accept-original-0001"
	type result struct {
		r Accepted
		e error
	}
	ch := make(chan result, 2)
	for _, svc := range []*Service{s, other} {
		go func(svc *Service) { r, e := svc.Start(ctx, principal, key, sub); ch <- result{r, e} }(svc)
	}
	a, b := <-ch, <-ch
	if a.e != nil || b.e != nil || a.r != b.r || a.r.Status != "QUEUED" {
		t.Fatal(a, b)
	}
	count("tasks", 1)
	count("attempts", 1)
	count("operations", 1)
	count("commands", 1)
	count("audit_outbox", 1)
	var database, role string
	if err := db1.QueryRowContext(ctx, "SELECT current_database(), current_user").Scan(&database, &role); err != nil {
		t.Fatal(err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args, err := json.Marshal(replayChildInput{database, role, key, sub, a.r})
	if err != nil {
		t.Fatal(err)
	}
	child := exec.CommandContext(ctx, binary, "-test.run", "^TestTaskReceiptInFreshProcess$")
	child.Env = append(os.Environ(), "TASK_REPLAY_CHILD="+string(args))
	if out, err := child.CombinedOutput(); err != nil {
		t.Fatalf("fresh process replay: %v\n%s", err, out)
	}
	count("tasks", 1)
	count("operations", 1)
	// Original key does not consult the expired/replaced config or fresh budget.
	auth.stale.Store(true)
	auth.blocked.Store(true)
	prior := auth.confirms.Load()
	r, e := other.Start(ctx, principal, key, sub)
	if e != nil || r != a.r || auth.confirms.Load() != prior {
		t.Fatal(r, e)
	}
	changed := sub
	changed.Input.Instruction = "different"
	_, e = s.Start(ctx, principal, key, changed)
	expectErr(t, e, KeyConflict)
	auth.revoked.Store(true)
	_, e = s.Start(ctx, principal, key, sub)
	expectErr(t, e, Forbidden)
	auth.revoked.Store(false)
	auth.stale.Store(false)
	auth.blocked.Store(false)
	_, e = other.Start(ctx, principal, "another-command-001", sub)
	expectErr(t, e, Conflict)
	task, e := other.GetTask(ctx, principal, a.r.Task)
	if e != nil || task.Config != *v.Effective || task.Status != "QUEUED" || task.Sequence != 0 || task.Mode != "LOCAL" {
		t.Fatal(task, e)
	}
	op, e := s.GetOperation(ctx, principal, a.r.Operation)
	if e != nil || op.Task != task.ID || op.Status != "QUEUED" || op.Failure != nil {
		t.Fatal(op, e)
	}
	wrong := principal
	wrong.Tenant = "another"
	_, e = s.GetTask(ctx, wrong, task.ID)
	expectErr(t, e, NotFound)
	var n int
	if e = db1.QueryRowContext(ctx, "SELECT count(*) FROM task_runtime.tasks").Scan(&n); e != nil || n != 0 {
		t.Fatalf("RLS leaked: %d %v", n, e)
	}
	v = preview()
	sub = Submit{in, v.Digest}
	auth.stale.Store(true)
	_, e = s.Start(ctx, principal, "stale-command-0001", sub)
	expectErr(t, e, Conflict)
	auth.stale.Store(false)
	wrong = principal
	wrong.Device = "other-device"
	_, e = s.Start(ctx, wrong, "wrong-device-0001", sub)
	expectErr(t, e, Conflict)
	auth.blocked.Store(true)
	_, e = s.Start(ctx, principal, "budget-command-001", sub)
	expectErr(t, e, Conflict)
	blocked, e := s.Preview(ctx, principal, in)
	if e != nil || blocked.Effective != nil || len(blocked.Modes) != 0 {
		t.Fatal(blocked, e)
	}
	auth.blocked.Store(false)
	auth.missingFence.Store(true)
	_, e = s.Preview(ctx, principal, in)
	expectErr(t, e, PolicyDown)
	auth.missingFence.Store(false)
	// Distinct keys cannot both consume one preview.
	for i, svc := range []*Service{s, other} {
		go func(i int, svc *Service) {
			r, e := svc.Start(ctx, principal, []string{"different-key-0001", "different-key-0002"}[i], sub)
			ch <- result{r, e}
		}(i, svc)
	}
	a, b = <-ch, <-ch
	if (a.e == nil) == (b.e == nil) {
		t.Fatal(a, b)
	}
	if a.e != nil {
		expectErr(t, a.e, Conflict)
	} else {
		expectErr(t, b.e, Conflict)
	}
	count("tasks", 2)
	// A deferred failure at commit rolls back every acceptance fact including audit intent.
	if _, e = owner.ExecContext(ctx, `CREATE FUNCTION task_runtime.fail_commit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'injected commit failure'; END $$; CREATE CONSTRAINT TRIGGER fail_commit AFTER INSERT ON task_runtime.audit_outbox DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION task_runtime.fail_commit()`); e != nil {
		t.Fatal(e)
	}
	v = preview()
	sub = Submit{in, v.Digest}
	_, e = s.Start(ctx, principal, "rollback-key-00001", sub)
	expectErr(t, e, Unknown)
	for _, table := range []string{"tasks", "attempts", "operations", "commands", "audit_outbox"} {
		count(table, 2)
	}
	if _, e = owner.ExecContext(ctx, `DROP TRIGGER fail_commit ON task_runtime.audit_outbox`); e != nil {
		t.Fatal(e)
	}
	r, e = other.Start(ctx, principal, "rollback-key-00001", sub)
	if e != nil || r.Task == "" {
		t.Fatal(r, e)
	}
	count("tasks", 3)
	short, _ := New(db1, auth, time.Microsecond)
	expired, e := short.Preview(ctx, principal, in)
	if e != nil {
		t.Fatal(e)
	}
	_, e = short.Start(ctx, principal, "expired-key-000001", Submit{in, expired.Digest})
	expectErr(t, e, Conflict)
	count("tasks", 3)
	// Exercise real HTTP handlers with the persisted repository and test-only auth.
	m := http.NewServeMux()
	if e = s.Mount(m, auth); e != nil {
		t.Fatal(e)
	}
	call := func(method, path, body, key string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer test-only")
		req.Header.Set("X-Task-Delegation", "test-delegation")
		req.Header.Set("X-Request-ID", "req-test")
		req.Header.Set("Content-Type", "application/json")
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		w := httptest.NewRecorder()
		m.ServeHTTP(w, req)
		return w
	}
	w := call("POST", "/internal/v1/runtime-config-resolutions", encode(resolution(in)), "")
	var resolved struct {
		Data Resolution `json:"data"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &resolved) != nil || !resolved.Data.Ref.valid() {
		t.Fatal(w.Code, w.Body.String())
	}
	ref := resolved.Data.Ref
	configURL := "/internal/v1/runtime-configs/" + ref.ID + "/versions/" + ref.Version + "?digest=" + ref.Digest + "&phase="
	w = call("GET", configURL+"CONFIRM", "", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call("GET", configURL+"EXECUTE&task_id=task&attempt_id=attempt&claim_id=claim&epoch=1", "", "")
	if w.Code != 503 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call("POST", "/internal/v1/task-drafts/preview", encode(map[string]any{"input": in}), "")
	var draft struct {
		Data Preview `json:"data"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &draft) != nil || draft.Data.Effective == nil {
		t.Fatal(w.Code, w.Body.String())
	}
	v = draft.Data
	w = call("POST", "/internal/v1/tasks", encode(map[string]any{"submission": Submit{in, v.Digest}}), "http-accept-000001")
	if w.Code != 202 || !strings.HasPrefix(w.Header().Get("Location"), "/internal/v1/task-operations/") || w.Header().Get("X-Request-ID") != "req-test" {
		t.Fatal(w.Code, w.Body.String(), w.Header())
	}
	w = call("GET", w.Header().Get("Location"), "", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var env struct {
		Data Operation `json:"data"`
	}
	if e = json.Unmarshal(w.Body.Bytes(), &env); e != nil || env.Data.Status != "QUEUED" {
		t.Fatal(env, e)
	}
	w = call("GET", "/internal/v1/tasks/"+env.Data.Task, "", "")
	var taskEnvelope struct {
		Data Task `json:"data"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &taskEnvelope) != nil || taskEnvelope.Data.Config != *v.Effective {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, e = db1.ExecContext(ctx, `UPDATE task_runtime.configs SET digest=digest`); e == nil {
		t.Fatal("acceptance role must not update immutable configs")
	}
	w = call("POST", "/internal/v1/task-drafts/preview", `{"input":{},"input":{}}`, "")
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	count("tasks", 4)
}
