package taskcoordinator

// 本文件用表驱动 t.Run 核对保守租约窗口与原键原报文读回（5.3）。
// 覆盖 expires_at−90s 基准、基准后 10 秒最迟续租、迟到回执封闭、
// 同键异参 409002、旧租约失效不恢复写权与不重计不补发的源码红线。
// 断言只证明开发线静态与隔离行为，不作联签、真实联验或生产放行证据。

import (
	"strings"
	"testing"
	"time"
)

// receiptFixture 构造现时查证权、原坐标与原报文齐备的原处理事实登记。
func receiptFixture() StoredReceiptFacts {
	return StoredReceiptFacts{
		ReadAuthority: true, ActionAuthority: true, OriginalKey: true,
		SameKeyDigest: true, ReceiptDecoded: true, OriginalCoordinates: true,
	}
}

// TestRenewalWindow 核对保守基准与最迟续租时刻只由 expires_at 推导。
func TestRenewalWindow(t *testing.T) {
	expires := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	cases := []struct {
		name      string
		basisWant time.Time
		lastWant  time.Time
	}{
		{"保守基准提前 90 秒", expires.Add(-90 * time.Second), expires.Add(-80 * time.Second)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			basis, latest := renewalWindow(expires)
			if !basis.Equal(tc.basisWant) || !latest.Equal(tc.lastWant) {
				t.Fatalf("保守窗口不符：%s / %s", basis, latest)
			}
			if time.Duration(leaseBasisLeadSeconds)*time.Second != 90*time.Second ||
				time.Duration(renewGraceSeconds)*time.Second != 10*time.Second {
				t.Fatal("保守基准与续租宽限须为已登记具名常量")
			}
		})
	}
}

// TestLeaseReceiptDecision 核对迟到成功回执不续活出站、超上界立即封闭。
func TestLeaseReceiptDecision(t *testing.T) {
	expires := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	basis, latest := renewalWindow(expires)
	cases := []struct {
		name       string
		expires    time.Time
		arrival    time.Time
		protection bool
		want       LeaseStep
	}{
		{"基准当刻可续租", expires, basis, true, LeaseRenew},
		{"窗口内可续租", expires, basis.Add(5 * time.Second), true, LeaseRenew},
		{"最迟续租时刻可续租", expires, latest, true, LeaseRenew},
		{"保守基准前不提前续租", expires, basis.Add(-time.Nanosecond), true, LeaseSeal},
		{"超上界立即封闭", expires, latest.Add(time.Nanosecond), true, LeaseSeal},
		{"旧保护期失效立即封闭", expires, basis, false, LeaseSeal},
		{"到期回执不续活", expires, expires, true, LeaseSeal},
		{"缺到期时刻保持未决", time.Time{}, basis, true, LeaseUndecided},
		{"缺到达时刻保持未决", expires, time.Time{}, true, LeaseUndecided},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := leaseReceiptDecision(tc.expires, tc.arrival, tc.protection); got != tc.want {
				t.Fatalf("迟到回执收口不符：%s != %s", got, tc.want)
			}
		})
	}
}

// TestStoredResultReadback 核对原键原报文读回、同键异参与失效租约不恢复写权。
func TestStoredResultReadback(t *testing.T) {
	base := receiptFixture()
	cases := []struct {
		name   string
		change func(*StoredReceiptFacts)
		want   Fault
	}{
		{"原键原报文读回原处理事实", func(*StoredReceiptFacts) {}, 0},
		{"同键异参 409002", func(f *StoredReceiptFacts) { f.SameKeyDigest = false }, KeyConflict},
		{"缺现时读权失败关闭", func(f *StoredReceiptFacts) { f.ReadAuthority = false }, PolicyDown},
		{"缺原动作授权失败关闭", func(f *StoredReceiptFacts) { f.ActionAuthority = false }, PolicyDown},
		{"换键重建失败关闭", func(f *StoredReceiptFacts) { f.OriginalKey = false }, PolicyDown},
		{"旧租约失效要求恢复写权", func(f *StoredReceiptFacts) { f.WriteRevival = true }, PolicyDown},
		{"原回执不可解码", func(f *StoredReceiptFacts) { f.ReceiptDecoded = false }, Internal},
		{"原坐标不符", func(f *StoredReceiptFacts) { f.OriginalCoordinates = false }, Internal},
		{"零值事实不补造", func(f *StoredReceiptFacts) { *f = StoredReceiptFacts{} }, PolicyDown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := base
			tc.change(&f)
			err := storedResultReadback(f)
			if tc.want == 0 && err != nil {
				t.Fatalf("原处理事实读回被误拒：%v", err)
			}
			if tc.want != 0 {
				expectErr(t, err, tc.want)
			}
		})
	}
}

// TestClaimRecoveryBoundsRedLines 核对原领取查证与保守租约在生产入口的红线。
func TestClaimRecoveryBoundsRedLines(t *testing.T) {
	stateReplay := functionBody(t, "results.go", "func (s *Service) stateReplay(")
	claimReplay := functionBody(t, "claims.go", "func (s *Service) claimReplay(")
	workerReplay := functionBody(t, "worker.go", "func (s *WorkerService) replay(")
	localRenew := functionBody(t, "claims.go", "func (s *Service) RenewLocal(")
	workerRenew := functionBody(t, "worker.go", "func (s *WorkerService) Renew(")
	complete := functionBody(t, "results.go", "func (s *Service) Complete(")
	workerComplete := functionBody(t, "worker_results.go", "func (s *WorkerService) Complete(")
	cases := []struct {
		name   string
		source string
		mark   string
		ban    bool
	}{
		{"集中原键读回判定接线", stateReplay, "storedResultReadback(StoredReceiptFacts{", false},
		{"现时查证权登记", stateReplay, `s.authorize(ctx, p, "task.read", task)`, false},
		{"原动作授权登记", stateReplay, "s.authorize(ctx, p, action, task)", false},
		{"原键原报文核对", stateReplay, "SameKeyDigest: old == d", false},
		{"原坐标核对", stateReplay, "snap.ID == task && snap.Attempt == attempt", false},
		{"读回不改写回执", stateReplay, "INSERT INTO task_runtime.state_commands", true},
		{"读回不补发追赶事件", stateReplay, "INSERT INTO task_runtime.events", true},
		{"原领取回执查证", claimReplay, "FROM task_runtime.claim_commands", false},
		{"领取同键异参 409002", claimReplay, "KeyConflict", false},
		{"领取回执现时读权", claimReplay, `"task.claim.read"`, false},
		{"Worker 原命令键查证", workerReplay, "FROM task_runtime.worker_commands", false},
		{"Worker 同键异参 409002", workerReplay, "KeyConflict", false},
		{"本机续租须现时未到期", localRenew, "!now.Before(c.Expires)", false},
		{"本机续租数据库围栏", localRenew, "expires_at>clock_timestamp()", false},
		{"本机续租不重计事件", localRenew, "INSERT INTO task_runtime.events", true},
		{"Worker 续租须现时未到期", workerRenew, "!now.Before(c.Expires)", false},
		{"Worker 续租不补发追赶", workerRenew, "INSERT INTO task_runtime.events", true},
		{"已持久处理结果事实", complete, "INSERT INTO task_runtime.results", false},
		{"Worker 已持久处理结果事实", workerComplete, "INSERT INTO task_runtime.results", false},
		{"409002 为已登记带码错误", idempotencySource(t, "model.go"), "Fault = 409002", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if strings.Contains(tc.source, tc.mark) == tc.ban {
				t.Fatalf("保守租约与原键读回红线不符：%s / 禁止=%v", tc.mark, tc.ban)
			}
		})
	}
}
