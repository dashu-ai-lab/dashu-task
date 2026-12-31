package taskcoordinator

// 本文件用表驱动 t.Run 核对「租户＋环境＋稳定服务调用方＋操作＋原键」键域。
// 覆盖规范化摘要、先验权、同键同参原回执、同键异参 409002、换键重放与未知查证。
// 提交应答丢失重启、换键重放与领取结果未知三类用例按源码口径与现网夹具边界核对。
// 缺 PostgreSQL 与子进程夹具的真实重放用例仍为阻塞，不以静态断言冒充通过。
// 断言只证明开发线行为，不作责任域联签、真实联验或生产放行证据。

import (
	"os"
	"strings"
	"testing"
)

// idempotencySource 读取指定仓内源码，供键域与查证顺序的红线核对。
func idempotencySource(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("读取 %s 失败：%v", name, err)
	}
	return string(data)
}

// TestIdempotencyKeyDomain 核对五元组键域与规范化摘要的稳定性。
func TestIdempotencyKeyDomain(t *testing.T) {
	base := []string{"tenant-1", "env-1", "caller-1", "task.create", "http-accept-000001"}
	cases := []struct {
		name   string
		parts  []string
		sameAs bool
	}{
		{"同键域同摘要", base, true},
		{"换租户", []string{"tenant-2", "env-1", "caller-1", "task.create", "http-accept-000001"}, false},
		{"换环境", []string{"tenant-1", "env-2", "caller-1", "task.create", "http-accept-000001"}, false},
		{"换调用方", []string{"tenant-1", "env-1", "caller-2", "task.create", "http-accept-000001"}, false},
		{"换操作", []string{"tenant-1", "env-1", "caller-1", "task.continue", "http-accept-000001"}, false},
		{"换原键", []string{"tenant-1", "env-1", "caller-1", "task.create", "http-accept-000002"}, false},
	}
	want := digest(base)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := digest(tc.parts)
			if !digestPattern.MatchString(got) {
				t.Fatalf("键域摘要格式不符：%s", got)
			}
			if (got == want) != tc.sameAs {
				t.Fatalf("键域必须逐维隔离：%s != %s", got, want)
			}
			if got != digest(tc.parts) {
				t.Fatal("同一键域必须产生规范化稳定摘要")
			}
		})
	}
}

// TestIdempotencyKeyValidation 核对原键格式边界，不接受换键或畸形键。
func TestIdempotencyKeyValidation(t *testing.T) {
	cases := []struct {
		name string
		key  string
		want bool
	}{
		{"十六位合法键", strings.Repeat("a", 16), true},
		{"带连字符与下划线", "http-accept_000001", true},
		{"过短", "short", false},
		{"超长", strings.Repeat("a", 129), false},
		{"含点号", "http.accept.000001", false},
		{"含空白", "http-accept-00001 ", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if keyPattern.MatchString(tc.key) != tc.want {
				t.Fatalf("原键格式判定不符：%q", tc.key)
			}
		})
	}
}

// TestKeyedReplayBoundaries 核对先验权、原回执、异参冲突与换键重放口径。
func TestKeyedReplayBoundaries(t *testing.T) {
	cases := []struct {
		name   string
		file   string
		mark   string
		guard  string
		before bool
	}{
		{"受理先验权", "service.go", `s.authorize(ctx, p, "task.create"`, `task_runtime.commands`, true},
		{"受理原键查证", "service.go", `c.command_key=$4`, `s.acceptPreview`, true},
		{"受理异参冲突", "service.go", `return Accepted{}, KeyConflict`, `return receipt, nil`, false},
		{"状态命令先验权", "results.go", `s.authorize(ctx, p, action, task)`, `s.stateReplay`, true},
		{"状态命令键域", "results.go", `action=$4 AND command_key=$5`, `saveStateReceipt`, false},
		{"领取命令键域", "claims.go", `action=$4 AND command_key=$5`, `KeyConflict`, true},
		{"Worker 命令键域", "worker.go", `action=$4 AND command_key=$5`, `KeyConflict`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source := idempotencySource(t, tc.file)
			mark, guard := strings.Index(source, tc.mark), strings.Index(source, tc.guard)
			if mark < 0 || guard < 0 {
				t.Fatalf("缺少键域或查证口径：%s / %s", tc.mark, tc.guard)
			}
			if tc.before && mark > guard {
				t.Fatal("先验权与原键查证顺序不得倒置")
			}
		})
	}
}

// TestUnknownReceiptVerification 核对三类未知用例沿原对象或原键查证、不换键重建。
func TestUnknownReceiptVerification(t *testing.T) {
	cases := []struct {
		name string
		file string
		mark string
	}{
		{"提交应答丢失重启查原对象", "service.go", `o.task_id FROM task_runtime.commands`},
		{"提交窗口未知保持未决", "http.go", `operationHTTP`},
		{"换键重放不重复占位", "results.go", `claimLock(ctx, t, p, action, key)`},
		{"领取结果未知按原键查证", "worker_results.go", `s.stateBegin(ctx, w, action, key`},
		{"领取结果未知读原回执", "worker_results.go", `if replay != nil`},
		{"未知不换键重建", "results.go", `OriginalKey: true`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source := idempotencySource(t, tc.file)
			if !strings.Contains(source, tc.mark) {
				t.Fatalf("缺少原对象／原键查证路径：%s", tc.mark)
			}
		})
	}
	// 真实新进程重放用例受 TASK_REPLAY_CHILD 与 PostgreSQL 夹具约束，登记为阻塞。
	source := idempotencySource(t, "service_test.go")
	if !strings.Contains(source, "TestTaskReceiptInFreshProcess") ||
		!strings.Contains(source, "TASK_REPLAY_CHILD") {
		t.Fatal("提交应答丢失重启的真实重放入口或夹具登记缺失")
	}
}
