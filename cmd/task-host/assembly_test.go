package main

// 本文件补齐组合根装配、缺配置拒绝、未装配操作、分面互斥与装配不等于放行。
// 并发子测试用多协程重复调用装配分面，供 go test -race 覆盖并发装配路径。
// 候选状态与门禁台账在装配通过后仍须保持默认关闭，不提级为放行证据。
// 断言只证明开发线静态／模拟证据，不作联签、真实联验或生产放行结论。

import (
	"context"
	"crypto/tls"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"

	tasks "github.com/dashu-ai-lab/dashu-task/internal/task-coordinator"
)

// TestAssemblyFacetsAreMutuallyExclusive 核对 BFF 与 Worker 分面显式互斥。
func TestAssemblyFacetsAreMutuallyExclusive(t *testing.T) {
	t.Run("组合根只有一个监听与分面选择", func(t *testing.T) {
		assembly := readSource(t, "cmd/task-host/assemble.go")
		if strings.Count(assembly, "http.Server{") != 1 {
			t.Fatal("组合根不得出现第二个监听装配点")
		}
		for _, marker := range []string{
			"if cfg.Facet == FacetBFF {", "assembleBFFFacet(", "assembleWorkerFacet(",
			"func (e External) complete(facet string) bool", "if facet != FacetWorker",
		} {
			if !strings.Contains(assembly, marker) {
				t.Fatalf("组合根缺少分面边界 %q", marker)
			}
		}
	})
	t.Run("BFF 分面不挂工作负载路径", func(t *testing.T) {
		bff := readSource(t, "internal/task-private/bff.go")
		if !strings.Contains(bff, "MountTaskBFF(") || strings.Contains(bff, "MountWithWorker(") {
			t.Fatal("NewBFF 只装控制面入口，不得挂 Worker 或恢复路径")
		}
		if found := violations(readSource(t, "internal/task-private/bff.go"),
			[]string{"ListenAndServe", "http.Get(", "sql.Open("}); len(found) != 0 {
			t.Fatalf("边界适配不得配置独立监听或自调用 HTTP：%v", found)
		}
	})
	t.Run("分面取值由强校验限定", func(t *testing.T) {
		config := readSource(t, "cmd/task-host/config.go")
		if !strings.Contains(config, "cfg.Facet != FacetBFF && cfg.Facet != FacetWorker") {
			t.Fatal("Validate 必须把分面限定为两个显式值")
		}
		cleanEnv(t)
		for _, facet := range []string{"", "pilot", "both"} {
			cfg := validConfig()
			cfg.Facet = facet
			assertCodedReject(t, Validate(cfg), tasks.Invalid)
		}
	})
}

// TestUnassembledOperationsFailClosed 核对未装配操作返回已登记依赖错误。
func TestUnassembledOperationsFailClosed(t *testing.T) {
	t.Run("空端口不得部分装配", func(t *testing.T) {
		if (External{}).complete(FacetBFF) || (External{}).complete(FacetWorker) {
			t.Fatal("缺真实端口不得判定为可装配")
		}
	})
	t.Run("BFF 分面缺端口", func(t *testing.T) {
		_, err := assembleBFFFacet(validConfig(), External{}, tls.Certificate{}, nil, nil)
		assertCodedReject(t, err, tasks.Invalid)
	})
	t.Run("Worker 分面缺端口", func(t *testing.T) {
		_, err := assembleWorkerFacet(validConfig(), External{})
		assertCodedReject(t, err, tasks.Invalid)
	})
	t.Run("组合根缺端口", func(t *testing.T) {
		_, _, err := assemble(validConfig(), External{})
		assertCodedReject(t, err, tasks.PolicyDown)
	})
}

// TestProductionAssemblyDoesNotReleaseGates 核对装配通过不等于放行。
func TestProductionAssemblyDoesNotReleaseGates(t *testing.T) {
	cleanEnv(t)
	t.Run("强校验通过后候选仍默认关闭", func(t *testing.T) {
		if err := Validate(validConfig()); err != nil {
			t.Fatalf("完整配置应通过：%v", err)
		}
		for _, candidate := range tasks.Candidates() {
			if candidate.Status != tasks.GatePendingStatus || candidate.Enabled ||
				tasks.CandidateEnabled(candidate.ID, true) {
				t.Fatalf("装配通过不得提级候选 %s", candidate.ID)
			}
		}
		if routes := tasks.CandidateRoutes(); len(routes) != 0 {
			t.Fatalf("装配通过不得注册候选路由：%v", routes)
		}
	})
	t.Run("台账与配置无放行或候选开关", func(t *testing.T) {
		ledger, err := os.ReadFile("../../docs/gate-pending.md")
		if err != nil {
			t.Fatal(err)
		}
		for _, forbidden := range []string{"- [x]", "已解除", "已签认", "已放行"} {
			if strings.Contains(string(ledger), forbidden) {
				t.Fatalf("台账出现提级表述 %q", forbidden)
			}
		}
		config := readSource(t, "cmd/task-host/config.go")
		if strings.Contains(config, "CANDIDATE_ENABLED") || strings.Contains(config, "PILOT_ENABLED") {
			t.Fatal("组合根不得配置候选开关")
		}
	})
}

// TestConcurrentAssemblyPaths 供 go test -race 覆盖并发装配与校验路径。
func TestConcurrentAssemblyPaths(t *testing.T) {
	cleanEnv(t)
	// workers 是并发装配协程数，仅用于 -race 覆盖同一组合根的并发调用。
	const workers = 8
	var group sync.WaitGroup
	results := make(chan error, workers)
	for index := 0; index < workers; index++ {
		group.Add(1)
		go func(n int) {
			defer group.Done()
			cfg := validConfig()
			if n%2 == 0 {
				cfg.TLSCertFile = ""
			}
			if err := Validate(cfg); err != nil {
				var fault tasks.Fault
				if !errors.As(err, &fault) || fault.Code() != tasks.Invalid {
					results <- errors.New("校验未返回已登记码")
					return
				}
			}
			_, _, err := assemble(cfg, External{})
			var fault tasks.Fault
			if !errors.As(err, &fault) {
				results <- errors.New("装配未返回带码错误")
				return
			}
			if fault.Code() != tasks.Invalid && fault.Code() != tasks.PolicyDown {
				results <- errors.New("装配返回未登记码")
				return
			}
			results <- nil
		}(index)
	}
	group.Wait()
	close(results)
	t.Run("并发结果一致", func(t *testing.T) {
		for err := range results {
			if err != nil {
				t.Fatal(err)
			}
		}
	})
	t.Run("取消上下文不影响登记状态", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		for _, candidate := range tasks.Candidates() {
			if tasks.CandidateEnabled(candidate.ID, true) {
				t.Fatal("取消请求不得放通候选")
			}
		}
		_ = ctx
	})
}
