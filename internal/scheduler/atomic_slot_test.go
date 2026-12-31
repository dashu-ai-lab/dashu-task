package scheduler

// 本文件用表驱动 t.Run 核对原子占位、原档替位与执行位释放（6.3）。
// 覆盖同事务与原四坐标锁定、跨实例重复申报、预检过期、锁外授权复核、
// 按形状切档／缺头／验权失败回退、不提前释放与仅可信 RELEASED 释放。
// 断言只证明开发线静态与隔离行为，不作联签、真实联验或生产放行证据。

import (
	"strings"
	"testing"
)

// slotFixture 构造可信首次登记、同事务、四坐标锁定且授权复核齐备的登记。
func slotFixture() SlotFacts {
	return SlotFacts{
		SameTransaction: true, OriginalClaimKey: true, RegistrationLocked: true,
		RevisionLocked: true, SlotRefLocked: true, TierLocked: true,
		AuthorizationOutsideLock: true, AuthorizationRechecked: true,
		TrustedFirstRegistration: true,
	}
}

// TestSlotAdmission 核对原子占位与执行位释放的边界裁决。
func TestSlotAdmission(t *testing.T) {
	base := slotFixture()
	cases := []struct {
		name   string
		change func(*SlotFacts)
		want   SlotStep
	}{
		{"事实齐备原子扣位", func(*SlotFacts) {}, SlotOccupy},
		{"原持久绑定替位", func(f *SlotFacts) {
			f.TrustedFirstRegistration, f.OriginalBindingKept = false, true
		}, SlotOccupy},
		{"可信 RELEASED 释放", func(f *SlotFacts) { f.TrustedReleased = true }, SlotRelease},
		{"按请求形状切档封闭", func(f *SlotFacts) { f.ShapeSelectedTier = true }, SlotSeal},
		{"缺头回退基础档封闭", func(f *SlotFacts) { f.MissingHeaderFallback = true }, SlotSeal},
		{"验权失败回退封闭", func(f *SlotFacts) { f.VerificationFailFallback = true }, SlotSeal},
		{"并挂双处理器封闭", func(f *SlotFacts) { f.DualHandlerMounted = true }, SlotSeal},
		{"缺替位依据保持未决", func(f *SlotFacts) {
			f.TrustedFirstRegistration = false
		}, SlotHold},
		{"跨实例重复申报", func(f *SlotFacts) { f.DuplicateDeclaration = true }, SlotHold},
		{"容量预检过期", func(f *SlotFacts) { f.PreflightExpired = true }, SlotHold},
		{"锁内等待远端授权", func(f *SlotFacts) {
			f.AuthorizationOutsideLock = false
		}, SlotHold},
		{"提交时未复核授权", func(f *SlotFacts) {
			f.AuthorizationRechecked = false
		}, SlotHold},
		{"容量与领取非同事务", func(f *SlotFacts) { f.SameTransaction = false }, SlotHold},
		{"换键重复申报", func(f *SlotFacts) { f.OriginalClaimKey = false }, SlotHold},
		{"原登记未锁定", func(f *SlotFacts) { f.RegistrationLocked = false }, SlotHold},
		{"原修订未锁定", func(f *SlotFacts) { f.RevisionLocked = false }, SlotHold},
		{"原执行位未锁定", func(f *SlotFacts) { f.SlotRefLocked = false }, SlotHold},
		{"原契约档未锁定", func(f *SlotFacts) { f.TierLocked = false }, SlotHold},
		{"租约到期不提前释放", func(f *SlotFacts) {
			f.LeaseExpired, f.TrustedReleased = true, true
		}, SlotHold},
		{"Pod 删除受理不提前释放", func(f *SlotFacts) {
			f.PodDeletionAccepted, f.TrustedReleased = true, true
		}, SlotHold},
		{"节点失联不提前释放", func(f *SlotFacts) {
			f.NodeUnreachable, f.TrustedReleased = true, true
		}, SlotHold},
		{"准备失败不提前释放", func(f *SlotFacts) {
			f.PreparationFailed, f.TrustedReleased = true, true
		}, SlotHold},
		{"零值事实不补造", func(f *SlotFacts) { *f = SlotFacts{} }, SlotHold},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := base
			tc.change(&f)
			if got := slotAdmission(f); got != tc.want {
				t.Fatalf("原子占位结论不符：%s != %s", got, tc.want)
			}
		})
	}
}

// TestAtomicSlotRedLines 核对生产事务锁、条件写与候选不并挂红线。
func TestAtomicSlotRedLines(t *testing.T) {
	worker := schedulerSource(t, "../task-coordinator/worker.go")
	claims := schedulerSource(t, "../task-coordinator/claims.go")
	catalog := schedulerSource(t, "../../docs/contract-catalog.md")
	cases := []struct {
		name   string
		source string
		mark   string
		ban    bool
	}{
		{"领取命令事务锁", worker, "workerLock(ctx, t, w, action, key)", false},
		{"执行位条件写", worker, "AND retired_at IS NULL AND expires_at>clock_timestamp()", false},
		{"本机续租条件写", claims, "AND retired_at IS NULL AND expires_at>clock_timestamp()", false},
		{"P0_BG 五项同路径登记", catalog, "P0_BG_TARGET_V1", false},
		{"候选不注册路由", schedulerCode(schedulerSource(t, "atomic_slot.go")), "http.HandleFunc", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if strings.Contains(tc.source, tc.mark) == tc.ban {
				t.Fatalf("原子占位红线不符：%s / 禁止=%v", tc.mark, tc.ban)
			}
		})
	}
}
