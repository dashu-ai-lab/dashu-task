package scheduler

// 本文件用表驱动 t.Run 核对计划发生、原键查证与停用竞态（6.1）。
// 覆盖停用／资格双顺序、回执丢失、夏令时与多副本重复触发、
// 换键重发与停用自动取消已受理任务被拒，以及三模块归位的源码红线。
// 断言只证明开发线静态与隔离行为，不作联签、真实联验或生产放行证据。

import (
	"os"
	"strings"
	"testing"
)

// schedulerSource 读取本模块或相邻模块的源码，供分层红线核对。
func schedulerSource(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// occurrenceFixture 构造计划已提交、意图同事务、原键且竞态串行的登记。
func occurrenceFixture() OccurrenceFacts {
	return OccurrenceFacts{
		PlanSaved: true, IntentInSameTx: true, Serialized: true,
		OriginalOccurrenceKey: true,
	}
}

// TestOccurrenceAdmission 核对双顺序竞态与未知回执只按原键查证。
func TestOccurrenceAdmission(t *testing.T) {
	base := occurrenceFixture()
	cases := []struct {
		name   string
		change func(*OccurrenceFacts)
		want   OccurrenceStep
	}{
		{"资格可取得且同键唯一", func(*OccurrenceFacts) {}, OccurrenceQualify},
		{"停用先提交旧发生不得取资格", func(f *OccurrenceFacts) {
			f.StopCommitted = true
		}, OccurrenceHold},
		{"资格先提交只归原在途交接", func(f *OccurrenceFacts) {
			f.StopCommitted, f.QualificationFirst = true, true
		}, OccurrenceInFlight},
		{"资格已取得不重复受理", func(f *OccurrenceFacts) {
			f.QualificationTaken = true
		}, OccurrenceHold},
		{"受理回执未知按原键查证", func(f *OccurrenceFacts) {
			f.ReceiptUnknown, f.QualificationTaken = true, true
		}, OccurrenceLookup},
		{"夏令时同发生重复触发", func(f *OccurrenceFacts) {
			f.DuplicateTrigger = true
		}, OccurrenceLookup},
		{"换键重发旧代次封闭", func(f *OccurrenceFacts) {
			f.CommandKeyChanged = true
		}, OccurrenceSeal},
		{"停用自动取消已受理任务封闭", func(f *OccurrenceFacts) {
			f.AutoCancelAccepted = true
		}, OccurrenceSeal},
		{"不按原发生键查证封闭", func(f *OccurrenceFacts) {
			f.OriginalOccurrenceKey = false
		}, OccurrenceSeal},
		{"计划未保存保持未决", func(f *OccurrenceFacts) { f.PlanSaved = false }, OccurrenceHold},
		{"意图未同事务保持未决", func(f *OccurrenceFacts) { f.IntentInSameTx = false }, OccurrenceHold},
		{"竞态未串行保持未决", func(f *OccurrenceFacts) { f.Serialized = false }, OccurrenceHold},
		{"零值事实不补造", func(f *OccurrenceFacts) { *f = OccurrenceFacts{} }, OccurrenceSeal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := base
			tc.change(&f)
			if got := occurrenceAdmission(f); got != tc.want {
				t.Fatalf("发生竞态裁决不符：%s != %s", got, tc.want)
			}
		})
	}
}

// TestOccurrenceRedLines 核对三模块归位与不建任务、不写其他领域仓储。
func TestOccurrenceRedLines(t *testing.T) {
	service := schedulerSource(t, "scheduler.go")
	port := schedulerSource(t, "../task-coordinator/schedule_acceptance.go")
	start := schedulerSource(t, "../task-coordinator/service.go")
	cases := []struct {
		name   string
		source string
		mark   string
		ban    bool
	}{
		{"调用方定义受理端口", service, "type Acceptance interface", false},
		{"发生键与命令键稳定绑定", service, "OccurrenceKey string", false},
		{"持久命令键查证", service, "intent.CommandKey == \"\"", false},
		{"进程内受理端口直连", service, "s.port.AcceptScheduled(", false},
		{"组内不调用自身 HTTP", service, "http.NewRequest", true},
		{"不写任务运行库", service, "INSERT INTO task_runtime", true},
		{"不配独立监听", service, "http.ListenAndServe", true},
		{"协调端口复用既有受理用例", port, "a.service.Start(ctx, p, key, sub)", false},
		{"协调模块不反向依赖调度模块", port, "internal/scheduler", true},
		{"受理事务边界", start, "func (s *Service) accept(", false},
		{"受理原键查证", start, "c.command_key=$4", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if strings.Contains(tc.source, tc.mark) == tc.ban {
				t.Fatalf("计划调度归位红线不符：%s / 禁止=%v", tc.mark, tc.ban)
			}
		})
	}
}
