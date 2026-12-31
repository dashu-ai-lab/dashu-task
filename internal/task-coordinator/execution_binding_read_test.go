package taskcoordinator

// 本文件用表驱动 t.Run 核对执行绑定与锁定配置的独立受众读取（5.4）。
// 覆盖 CONFIRM／EXECUTE 分离、锁版读回原发布代次与原 accept_before，
// 以及 CONFIRM 越界读执行坐标、补绑定重算、按形状选 PILOT 三类反例。
// 源码红线只证明开发线静态与隔离行为，不作联签、真实联验或生产放行证据。

import (
	"strings"
	"testing"
)

// bindingFixture 构造 runtimeRead 受众下 EXECUTE 锁定配置读回的齐备事实。
func bindingFixture() ExecutionBindingFacts {
	return ExecutionBindingFacts{
		Audience: audienceRuntimeRead, Phase: phaseExecute, DeviceProof: true,
		ExecuteRead: true, LockedVersion: true, AcceptBefore: true,
	}
}

// TestExecutionBindingRead 核对三类反例与受众／阶段分域一律失败关闭。
func TestExecutionBindingRead(t *testing.T) {
	base := bindingFixture()
	cases := []struct {
		name   string
		change func(*ExecutionBindingFacts)
		want   Fault
	}{
		{"EXECUTE 锁版读回", func(*ExecutionBindingFacts) {}, 0},
		{"CONFIRM 基础档确认", func(f *ExecutionBindingFacts) {
			f.Phase, f.DeviceProof, f.ExecuteRead = phaseConfirm, false, false
		}, 0},
		{"错误受众", func(f *ExecutionBindingFacts) { f.Audience = "taskBff" }, Unauthorized},
		{"未知阶段", func(f *ExecutionBindingFacts) { f.Phase = "" }, Invalid},
		{"CONFIRM 越界读 EXECUTE 坐标", func(f *ExecutionBindingFacts) {
			f.Phase, f.DeviceProof = phaseConfirm, false
		}, Forbidden},
		{"CONFIRM 借设备证明越界", func(f *ExecutionBindingFacts) { f.Phase = phaseConfirm }, Forbidden},
		{"按字段形状选择 PILOT", func(f *ExecutionBindingFacts) { f.ShapePickedPilot = true }, Invalid},
		{"EXECUTE 缺实际设备证明", func(f *ExecutionBindingFacts) { f.DeviceProof = false }, Unauthorized},
		{"只读验真成功冒充执行接通", func(f *ExecutionBindingFacts) { f.ExecuteRead = false }, Unauthorized},
		{"补绑定重算 accept_before", func(f *ExecutionBindingFacts) { f.AcceptBefore = false }, PolicyDown},
		{"按最新配置改绑在途坐标", func(f *ExecutionBindingFacts) { f.LockedVersion = false }, PolicyDown},
		{"零值事实不补造受众", func(f *ExecutionBindingFacts) { *f = ExecutionBindingFacts{} }, Unauthorized},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := base
			tc.change(&f)
			err := executionBindingRead(f)
			if tc.want == 0 {
				if err != nil {
					t.Fatalf("执行绑定读回被误拒：%v", err)
				}
				return
			}
			expectErr(t, err, tc.want)
		})
	}
}

// TestExecutionBindingRedLines 核对生产入口的独立受众、锁版与现时阻断坐标。
func TestExecutionBindingRedLines(t *testing.T) {
	identity := idempotencySource(t, "identity_scope.go")
	endpoint := functionBody(t, "http.go", "func endpoint(")
	configHTTP := functionBody(t, "http.go", "func (s *Service) configHTTP(")
	recoveryConfig := functionBody(t, "worker_http.go", "func (s *WorkerService) recoveryConfig(")
	recoveryBinding := functionBody(t, "worker_http.go", "func (s *WorkerService) recoveryBinding(")
	adapter := functionBody(t, "worker_http.go", "func (a executionReadAdapter) AuthenticateRecovery(")
	readExec := functionBody(t, "worker.go", "func (s *WorkerService) readExecution(")
	readConfig := functionBody(t, "claims.go", "func (s *Service) ReadExecutionConfig(")
	readCurrent := functionBody(t, "claims.go", "func (s *Service) readCurrent(")
	decodeBounds := functionBody(t, "execution_bounds_https.go", "func decodeCurrentBounds(")
	cases := []struct {
		name   string
		source string
		mark   string
		ban    bool
	}{
		{"独立受众常量", identity, `audienceRuntimeRead`, false},
		{"CONFIRM 阶段常量", identity, `phaseConfirm`, false},
		{"EXECUTE 阶段常量", identity, `phaseExecute`, false},
		{"受众阶段同时核验", identity, "func verifyAudiencePhase(", false},
		{"入口核对受众阶段", endpoint, "verifyAudiencePhase(audience, credentials.RuntimePhase)", false},
		{"EXECUTE 读锁版配置", configHTTP, `s.ReadExecutionConfig(`, false},
		{"CONFIRM 只做发布确认", configHTTP, `s.ConfirmConfig(`, false},
		{"CONFIRM 不越界读执行正文", configHTTP, `q.Get("phase") != "CONFIRM"`, false},
		{"配置入口不按形状切档", configHTTP, "PILOT", true},
		{"配置读取独立受众", recoveryConfig, `scopedEndpoint("runtimeRead"`, false},
		{"CONFIRM 不得进入 Worker 执行读", recoveryConfig, `c.RuntimePhase != "EXECUTE"`, false},
		{"配置读取独立动作", recoveryConfig, "workerConfigReadAction", false},
		{"集中受众判定接线", recoveryConfig, "executionBindingRead(ExecutionBindingFacts{", false},
		{"锁版读回核对发布代次", recoveryConfig, `b.Config != ref`, false},
		{"恢复配置入口不按形状切档", recoveryConfig, "PILOT", true},
		{"绑定读取独立受众", recoveryBinding, `scopedEndpoint("taskRecovery"`, false},
		{"绑定读取独立入口", recoveryBinding, `s.ReadBinding(`, false},
		{"设备传输证明先验", adapter, `v.CertificateProof == ""`, false},
		{"EXECUTE 受众阶段配对", adapter, `c.RuntimePhase != "EXECUTE"`, false},
		{"读端口动作精确授权", readExec, "s.authorize(ctx, w, action)", false},
		{"原四元组坐标核对", readExec, "v.attempt != attempt || c.Epoch != epoch", false},
		{"原 accept_before 期限", readExec, "context.WithDeadline(ctx, c.Expires)", false},
		{"现时阻断核对", readExec, "s.task.authority.Confirm(readCtx, p, v.config)", false},
		{"本机锁版读回核对代次", readConfig, `b.Config != r`, false},
		{"本机绑定读取独立动作", readConfig, `"task.execution-binding.read"`, false},
		{"现时任务状态复核", readCurrent, "s.verifyLive(ctx, p, v)", false},
		{"现时租约围栏", readCurrent, "!now.Before(c.Expires)", false},
		{"发布摘要错绑拒绝", decodeBounds, "wire.Key != key", false},
		{"发布代次过期拒绝", decodeBounds, "!time.Now().Before(wire.ValidUntil)", false},
		{"执行能力精确匹配", decodeBounds, "!exactBounds(facts, wire.Resources)", false},
		{"两类读动作分离", idempotencySource(t, "policy.go"), "workerConfigReadAction", false},
		{"绑定动作独立登记", idempotencySource(t, "policy.go"), "workerBindingAction", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if strings.Contains(tc.source, tc.mark) == tc.ban {
				t.Fatalf("执行绑定受众红线不符：%s / 禁止=%v", tc.mark, tc.ban)
			}
		})
	}
}
