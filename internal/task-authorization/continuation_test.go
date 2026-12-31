package taskauthorization

// 本文件用表驱动 t.Run 核对执行期持续校验与凭据边界（7.3）。
// 覆盖续租顺带刷新委托、模块调用自身 HTTP、跨模块仓储访问、
// 跳过条件写四类反例与撤权后新准入立即拒绝。
// 断言只证明开发线静态与隔离行为，不作联签、真实联验或生产放行证据。

import (
	"strings"
	"testing"
)

// continuationFixture 构造身份、泳道、领取、纪元与端口边界齐备的登记。
func continuationFixture() ContinuationFacts {
	return ContinuationFacts{
		CurrentIdentity: true, CurrentLane: true, CurrentClaim: true,
		CurrentEpoch: true, SameHostDirectPort: true, CrossHostPrivateTransport: true,
		OriginalIdempotencyKept: true, ConditionalWriteKept: true,
	}
}

// TestExecutionContinuation 核对执行期持续校验与四类反例。
func TestExecutionContinuation(t *testing.T) {
	base := continuationFixture()
	cases := []struct {
		name   string
		change func(*ContinuationFacts)
		want   Decision
	}{
		{"现时事实齐备继续", func(*ContinuationFacts) {}, Decision{Allow, Eligible}},
		{"续租顺带刷新委托", func(f *ContinuationFacts) {
			f.RenewRefreshesCredential = true
		}, Decision{Deny, Ineligible}},
		{"续租扩大受众", func(f *ContinuationFacts) {
			f.RenewWidensAudience = true
		}, Decision{Deny, Ineligible}},
		{"授权模块签令牌", func(f *ContinuationFacts) {
			f.TokenIssuedByAuthorization = true
		}, Decision{Deny, Ineligible}},
		{"授权模块新增业务表", func(f *ContinuationFacts) {
			f.NewBusinessTable = true
		}, Decision{Deny, Ineligible}},
		{"模块调用自身 HTTP", func(f *ContinuationFacts) { f.SelfHTTPCall = true }, Decision{Deny, Ineligible}},
		{"跨模块仓储访问", func(f *ContinuationFacts) {
			f.CrossModuleRepository = true
		}, Decision{Deny, Ineligible}},
		{"撤权后新准入立即拒绝", func(f *ContinuationFacts) {
			f.RevocationSinceLastCheck = true
		}, Decision{Deny, Ineligible}},
		{"当前身份未验真", func(f *ContinuationFacts) {
			f.CurrentIdentity = false
		}, Decision{Undetermined, UnknownEvidence}},
		{"泳道不一致", func(f *ContinuationFacts) {
			f.CurrentLane = false
		}, Decision{Undetermined, UnknownEvidence}},
		{"领取围栏不一致", func(f *ContinuationFacts) {
			f.CurrentClaim = false
		}, Decision{Undetermined, UnknownEvidence}},
		{"旧纪元迟到请求", func(f *ContinuationFacts) {
			f.CurrentEpoch = false
		}, Decision{Undetermined, UnknownEvidence}},
		{"同宿主未走应用端口", func(f *ContinuationFacts) {
			f.SameHostDirectPort = false
		}, Decision{Undetermined, UnknownEvidence}},
		{"跨宿主非私有传输", func(f *ContinuationFacts) {
			f.CrossHostPrivateTransport = false
		}, Decision{Undetermined, UnknownEvidence}},
		{"跳过原幂等键域", func(f *ContinuationFacts) {
			f.OriginalIdempotencyKept = false
		}, Decision{Undetermined, UnknownEvidence}},
		{"跳过条件写", func(f *ContinuationFacts) {
			f.ConditionalWriteKept = false
		}, Decision{Undetermined, UnknownEvidence}},
		{"零值事实失败关闭", func(f *ContinuationFacts) {
			*f = ContinuationFacts{}
		}, Decision{Undetermined, UnknownEvidence}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := base
			tc.change(&f)
			if got := executionContinuation(f); got != tc.want {
				t.Fatalf("执行期判定不符：%+v != %+v", got, tc.want)
			}
		})
	}
}

// TestContinuationRedLines 核对续租只收口租约与同宿主端口直连。
func TestContinuationRedLines(t *testing.T) {
	claims := authorizationSource(t, "../task-coordinator/claims.go")
	worker := authorizationSource(t, "../task-coordinator/worker.go")
	port := authorizationSource(t, "../task-coordinator/schedule_acceptance.go")
	scheduler := authorizationSource(t, "../scheduler/scheduler.go")
	module := authorizationSource(t, "continuation.go")
	cases := []struct {
		name   string
		source string
		mark   string
		ban    bool
	}{
		{"本机续租不续签凭据", claims, "func (s *Service) RenewLocal(", false},
		{"Worker 续租只收口租约", worker, `out.NextAction = "CANCEL"`, false},
		{"Worker 续租沿用原键", worker, "workerLock(ctx, t, w, action, key)", false},
		{"同宿主端口复用受理用例", port, "a.service.Start(ctx, p, key, sub)", false},
		{"调度模块调用方端口", scheduler, "type Acceptance interface", false},
		{"调度模块不调用自身 HTTP", scheduler, "http.NewRequest", true},
		{"授权模块不签令牌", module, "jwt.", true},
		{"本机续租不刷新委托", claims, "BootstrapWorker", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if strings.Contains(tc.source, tc.mark) == tc.ban {
				t.Fatalf("执行期边界红线不符：%s / 禁止=%v", tc.mark, tc.ban)
			}
		})
	}
}
