package main

// 本文件核对三模块归位后计划调度只经进程内受理端口接入协调模块。
// 静态断言覆盖自身 HTTP、独立监听、跨领域仓储与逻辑标识四类边界。
// 行为断言用同一端口桩核对原键、提交事实与回执不被改写或跳过。
// 结论仅为开发线静态／模拟证据，不提级为联签或真实联验。

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dashu-ai-lab/dashu-task/internal/scheduler"
	tasks "github.com/dashu-ai-lab/dashu-task/internal/task-coordinator"
)

// 端口由调用方（scheduler）定义，协调模块按方法签名结构化满足。
var _ scheduler.Acceptance = tasks.ScheduleAcceptance{}

// recordingPort 记录端口收到的受理参数，用于核对原键与提交事实。
type recordingPort struct {
	key string       // 受理时收到的原发生键，用于核对不换键。
	sub tasks.Submit // 受理时收到的原提交事实，用于核对未改写载荷。
	got int          // 端口被调用次数，用于核对只受理一次。
	err error        // 预置的依赖错误，用于核对失败关闭分支。
}

// AcceptScheduled 返回固定原受理回执，不改变入参，不重试或换键。
func (p *recordingPort) AcceptScheduled(
	_ context.Context, _ tasks.Principal, key string, sub tasks.Submit,
) (tasks.Accepted, error) {
	p.key, p.sub, p.got = key, sub, p.got+1
	if p.err != nil {
		return tasks.Accepted{}, p.err
	}
	return tasks.Accepted{Operation: "op-1", Status: "ACCEPTED", Task: "task-1"}, nil
}

// TestSchedulerUsesInProcessAcceptancePort 核对端口调用复用原键与提交事实。
func TestSchedulerUsesInProcessAcceptancePort(t *testing.T) {
	port := &recordingPort{}
	service, err := scheduler.New(port)
	if err != nil {
		t.Fatalf("调度领域装配失败：%v", err)
	}
	intent := scheduler.Intent{
		OccurrenceKey: "occurrence-1", CommandKey: "command-1",
		Principal:  tasks.Principal{Tenant: "tenant", Environment: "environment"},
		Submission: tasks.Submit{PreviewDigest: "digest-1"},
	}
	t.Run("原键原事实受理", func(t *testing.T) {
		receipt, err := service.Dispatch(context.Background(), intent)
		if err != nil || receipt.Operation != "op-1" || receipt.Task != "task-1" {
			t.Fatalf("受理回执不符：%v %+v", err, receipt)
		}
		if port.got != 1 || port.key != intent.CommandKey ||
			port.sub.PreviewDigest != intent.Submission.PreviewDigest {
			t.Fatal("组内直连不得改键、改提交事实或重复受理")
		}
	})
	t.Run("受理失败不伪造成功", func(t *testing.T) {
		port.err = tasks.PolicyDown
		receipt, err := service.Dispatch(context.Background(), intent)
		if !errors.Is(err, tasks.PolicyDown) || receipt.Operation != "" {
			t.Fatal("权威不可用须带已登记码失败关闭，不返回成功回执")
		}
	})
	t.Run("意图缺项拒绝", func(t *testing.T) {
		for name, broken := range map[string]scheduler.Intent{
			"缺发生键":  {CommandKey: "command-1", Submission: tasks.Submit{PreviewDigest: "digest-1"}},
			"缺命令键":  {OccurrenceKey: "occurrence-1", Submission: tasks.Submit{PreviewDigest: "digest-1"}},
			"缺预览摘要": {OccurrenceKey: "occurrence-1", CommandKey: "command-1"},
		} {
			t.Run(name, func(t *testing.T) {
				_, err := service.Dispatch(context.Background(), broken)
				if !errors.Is(err, tasks.Invalid) {
					t.Fatal("缺项须带已登记码拒绝，不换键补发")
				}
			})
		}
	})
	t.Run("缺端口失败关闭", func(t *testing.T) {
		if _, err := scheduler.New(nil); !errors.Is(err, tasks.PolicyDown) {
			t.Fatal("缺受理端口须按依赖不可用失败关闭")
		}
	})
}

// TestSchedulerHasNoIndependentListenerOrRepository 核对调度领域不越界。
func TestSchedulerHasNoIndependentListenerOrRepository(t *testing.T) {
	t.Run("调度领域不访问自身 HTTP 或跨领域仓储", func(t *testing.T) {
		source := readSource(t, "internal/scheduler/scheduler.go")
		if found := violations(source, []string{
			"net/http", "http.Get(", "http.Client{", "ListenAndServe",
			"database/sql", "ExecContext(", "INSERT INTO ", "UPDATE ",
			"task_runtime", "task_material", "sql.Open(",
		}); len(found) != 0 {
			t.Fatalf("调度领域出现越界写法：%v", found)
		}
	})
	t.Run("同宿主端口与外部 API 执行同一业务验证", func(t *testing.T) {
		adapter := readSource(t, "internal/task-coordinator/schedule_acceptance.go")
		service := readSource(t, "internal/task-coordinator/service.go")
		for _, marker := range []string{"a.service.Start(", "func (s *Service) Start("} {
			if !strings.Contains(adapter+service, marker) {
				t.Fatalf("缺少同一受理用例标记 %q", marker)
			}
		}
		if !strings.Contains(service, "return s.accept(") ||
			!strings.Contains(service, "keyPattern.MatchString(key)") {
			t.Fatal("受理用例必须保留幂等键与条件写校验")
		}
	})
	t.Run("dashu-scheduler 只作逻辑领域标识", func(t *testing.T) {
		config := readSource(t, "cmd/task-host/config.go")
		if strings.Contains(config, "SCHEDULER_ADDR") ||
			strings.Contains(config, "SCHEDULER_LISTEN") {
			t.Fatal("不得为调度模块登记独立监听地址")
		}
		if _, err := os.Stat(filepath.Join(repoRoot, "cmd/dashu-scheduler")); err == nil {
			t.Fatal("不得新增 dashu-scheduler 独立进程入口")
		}
		if _, err := os.Stat(filepath.Join(repoRoot, "database/scheduler")); err == nil {
			t.Fatal("不得新增独立调度库或第 14 逻辑库")
		}
	})
}
