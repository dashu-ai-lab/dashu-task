package main

// 本文件用表驱动 t.Run 核对组合根到领域的单向依赖与三类架构红线反例。
// 静态扫描只判定可执行源码，注释中的口径说明不参与依赖判定。
// 反例用例把同样的扫描函数作用于故意注入的源码，验证会按预期失败。
// 断言只证明开发线静态口径，不代表联签、真实联验或生产放行。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// repoRoot 是相对本包目录解析的仓根，避免依赖执行时绝对工作目录。
const repoRoot = "../.."

// readSource 读取源码并剥离整行注释，防止注释中的口径误判为依赖。
func readSource(t *testing.T, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot, rel))
	if err != nil {
		t.Fatalf("读取 %s 失败：%v", rel, err)
	}
	return executableLines(string(data))
}

// executableLines 去掉以 // 开头的注释行，保留其余可执行源码。
func executableLines(body string) string {
	lines := make([]string, 0)
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

// violations 返回源码中出现的越界依赖或业务越权写法。
func violations(body string, banned []string) []string {
	found := make([]string, 0)
	source := executableLines(body)
	for _, marker := range banned {
		if strings.Contains(source, marker) {
			found = append(found, marker)
		}
	}
	return found
}

// redLines 是分层与领域边界的只读扫描口径，反例验证复用同一份清单。
var redLines = []struct {
	name   string
	rel    string
	banned []string
}{
	{"授权模块不反向依赖协调器或边界适配", "internal/task-authorization/admission.go", []string{
		"github.com/dashu-ai-lab/dashu-task/internal/task-coordinator",
		"github.com/dashu-ai-lab/dashu-task/internal/task-private",
		"database/sql", "*sql.DB", "net/http"}},
	{"协调器不反向依赖组合根或边界适配", "internal/task-coordinator/model.go", []string{
		"github.com/dashu-ai-lab/dashu-task/cmd/",
		"github.com/dashu-ai-lab/dashu-task/internal/task-private", "ListenAndServe"}},
	{"请求处理器不直接更新账本", "internal/task-coordinator/http.go", []string{
		"UPDATE ", "INSERT INTO ", "DELETE FROM ", "BeginTx("}},
	{"边界适配不开启事务或注册独立监听", "internal/task-private/bff.go", []string{
		"BeginTx(", "ListenAndServe", "sql.Open("}},
	{"组合根不直连仓储或开启事务", "cmd/task-host/assemble.go", []string{
		"sql.Open(", "BeginTx(", "pgstore", "ListenAndServe("}},
}

// TestArchitectureRedLines 核对真实源码无越界依赖与账本直写。
func TestArchitectureRedLines(t *testing.T) {
	for _, tc := range redLines {
		t.Run(tc.name, func(t *testing.T) {
			if found := violations(readSource(t, tc.rel), tc.banned); len(found) != 0 {
				t.Fatalf("%s 出现越界写法 %v", tc.rel, found)
			}
		})
	}
}

// TestArchitectureRedLineCounterexamples 核对三类注入反例会按预期失败。
func TestArchitectureRedLineCounterexamples(t *testing.T) {
	cases := []struct {
		name   string
		body   string
		banned []string
	}{
		{"反向依赖注入", `package taskauthorization
import tasks "github.com/dashu-ai-lab/dashu-task/internal/task-private"
var _ = tasks.NewBFF`, redLines[0].banned},
		{"连接池传入纯判定规则", `package taskauthorization
import "database/sql"
func decide(db *sql.DB) {}`, redLines[0].banned},
		{"请求处理器直接更新账本", `package taskcoordinator
func handler() { _, _ = db.Exec("UPDATE task_runtime.tasks SET stage='DONE'") }`, redLines[2].banned},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if found := violations(tc.body, tc.banned); len(found) == 0 {
				t.Fatal("架构红线必须拒绝该反例")
			}
		})
	}
	t.Run("干净源码不被误判", func(t *testing.T) {
		if found := violations("package taskauthorization\nfunc decide() bool { return false }",
			redLines[0].banned); len(found) != 0 {
			t.Fatalf("干净源码不得被误判：%v", found)
		}
	})
}

// TestNarrowPortsInjectedThroughAssembly 核对窄端口经装配注入且事务在应用层。
func TestNarrowPortsInjectedThroughAssembly(t *testing.T) {
	t.Run("窄端口数量与装配注入", func(t *testing.T) {
		files, err := filepath.Glob(filepath.Join(repoRoot, "internal/task-coordinator/*.go"))
		if err != nil || len(files) == 0 {
			t.Fatal("未找到协调器源码")
		}
		ports := 0
		for _, file := range files {
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			ports += strings.Count(executableLines(string(data)), "interface {")
		}
		if ports < 34 {
			t.Fatalf("窄端口数量应不少于 34，实际 %d", ports)
		}
		assembly := readSource(t, "cmd/task-host/assemble.go")
		for _, port := range []string{
			"tasks.Authority", "tasks.ClaimAuthority", "tasks.ResultAuthority",
			"tasks.WorkerAuthority", "tasks.Authenticator", "taskprivate.NewBFF",
			"MountWithWorker",
		} {
			if !strings.Contains(assembly, port) {
				t.Fatalf("装配缺少窄端口或显式分面 %s", port)
			}
		}
	})
	t.Run("事务边界在应用用例而非传输层", func(t *testing.T) {
		service := readSource(t, "internal/task-coordinator/claims.go")
		if !strings.Contains(service, "ExecContext(") {
			t.Fatal("领取事务应由应用用例划定")
		}
		if found := violations(readSource(t, "internal/task-coordinator/http.go"),
			[]string{"BeginTx(", "ExecContext("}); len(found) != 0 {
			t.Fatalf("传输层不得开启事务或直写账本：%v", found)
		}
	})
}
