package taskcoordinator

// 本文件用表驱动 t.Run 核对结果报告与独立接纳分离（5.5）。
// 覆盖首次成功须非空确切 Ref、仅 FAILED 传六位 failure_code、
// 五类权威事实分别核对、失联／失租／无权不补报与员工列表接口不用于接纳。
// 源码红线只证明开发线静态与隔离行为，不作联签、真实联验或生产放行证据。

import (
	"strings"
	"testing"
)

// reportFixture 构造成功报告且五类权威事实齐备的独立接纳登记。
func reportFixture() ResultReportFacts {
	return ResultReportFacts{
		Outcome: outcomeSucceeded, NonEmptyProof: true,
		ExecutionTerminated: true, RealInvocation: true, MeteringConfirmed: true,
		CurrentEpoch: true, ExactArtifact: true,
		ReportOnly: true, LeaseValid: true, SameKeyDigest: true,
	}
}

// TestValidFailureCode 核对只接受已登记六位异步错误码。
func TestValidFailureCode(t *testing.T) {
	cases := []struct {
		name string
		code int64
		want bool
	}{
		{"下界", sixDigitCodeMin, true},
		{"已登记异步码", 500001, true},
		{"上界", sixDigitCodeMax, true},
		{"下界外", sixDigitCodeMin - 1, false},
		{"上界外", sixDigitCodeMax + 1, false},
		{"零值", 0, false},
		{"负数", -1, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := validFailureCode(tc.code); got != tc.want {
				t.Fatalf("六位失败码判定不符：%d", tc.code)
			}
		})
	}
}

// TestResultReportAdmission 核对报告边界、结果形状与五类权威事实。
func TestResultReportAdmission(t *testing.T) {
	base := reportFixture()
	cases := []struct {
		name   string
		change func(*ResultReportFacts)
		want   Fault
	}{
		{"成功且证据齐备", func(*ResultReportFacts) {}, 0},
		{"FAILED 传六位失败码", func(f *ResultReportFacts) {
			f.Outcome, f.SixDigitFailure, f.NonEmptyProof = outcomeFailed, true, false
		}, 0},
		{"CANCELLED 终态报告", func(f *ResultReportFacts) {
			f.Outcome, f.NonEmptyProof = outcomeCancelled, false
		}, 0},
		{"首次成功缺确切 Ref", func(f *ResultReportFacts) { f.NonEmptyProof = false }, Conflict},
		{"成功报告携带失败码", func(f *ResultReportFacts) { f.SixDigitFailure = true }, Conflict},
		{"FAILED 缺六位失败码", func(f *ResultReportFacts) { f.Outcome = outcomeFailed }, Invalid},
		{"CANCELLED 携带失败码", func(f *ResultReportFacts) {
			f.Outcome, f.SixDigitFailure = outcomeCancelled, true
		}, Conflict},
		{"未知报告状态", func(f *ResultReportFacts) { f.Outcome = "RECONCILING" }, Conflict},
		{"员工列表读路径代替接纳", func(f *ResultReportFacts) { f.AuthorityRead = true }, Unauthorized},
		{"入口越过报告边界", func(f *ResultReportFacts) { f.ReportOnly = false }, Unauthorized},
		{"失租不补报", func(f *ResultReportFacts) { f.LeaseValid = false }, KeyConflict},
		{"同键异参不补报", func(f *ResultReportFacts) { f.SameKeyDigest = false }, KeyConflict},
		{"执行终止未确认", func(f *ResultReportFacts) { f.ExecutionTerminated = false }, PolicyDown},
		{"真实调用未确认", func(f *ResultReportFacts) { f.RealInvocation = false }, PolicyDown},
		{"计量事实未确认", func(f *ResultReportFacts) { f.MeteringConfirmed = false }, PolicyDown},
		{"旧纪元不接纳", func(f *ResultReportFacts) { f.CurrentEpoch = false }, PolicyDown},
		{"成果版本非确切", func(f *ResultReportFacts) { f.ExactArtifact = false }, PolicyDown},
		{"零值事实失败关闭", func(f *ResultReportFacts) { *f = ResultReportFacts{} }, Unauthorized},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := base
			tc.change(&f)
			err := resultReportAdmission(f)
			if tc.want == 0 {
				if err != nil {
					t.Fatalf("独立接纳被误拒：%v", err)
				}
				return
			}
			expectErr(t, err, tc.want)
		})
	}
}

// TestResultReportRedLines 核对两处完成入口与员工列表读路径的职责边界。
func TestResultReportRedLines(t *testing.T) {
	complete := functionBody(t, "results.go", "func (s *Service) Complete(")
	workerComplete := functionBody(t, "worker_results.go", "func (s *WorkerService) Complete(")
	resultHTTP := functionBody(t, "results_http.go", "func (s *Service) resultHTTP(")
	valid := functionBody(t, "results.go", "func validResult(")
	list := idempotencySource(t, "list.go")
	listAuthority := idempotencySource(t, "list_authority.go")
	cases := []struct {
		name   string
		source string
		mark   string
		ban    bool
	}{
		{"本机集中接纳判定接线", complete, "resultReportAdmission(ResultReportFacts{", false},
		{"本机报告只是报告", complete, "s.results.VerifyResult", false},
		{"本机权威成果验权", complete, "AuthorizeArtifacts", false},
		{"本机现纪元与租约围栏", complete, "s.currentForWrite", false},
		{"本机未决保持 RECONCILING", complete, `"RECONCILING"`, false},
		{"本机结果持久登记", complete, "INSERT INTO task_runtime.results", false},
		{"Worker 集中接纳判定接线", workerComplete, "resultReportAdmission(ResultReportFacts{", false},
		{"Worker 报告只是报告", workerComplete, "VerifyWorkerResult", false},
		{"Worker 权威成果验权", workerComplete, "AuthorizeWorkerArtifacts", false},
		{"Worker 现时动作授权", workerComplete, "s.permit(ctx, w, p, v, action)", false},
		{"Worker 未决保持 RECONCILING", workerComplete, `"RECONCILING"`, false},
		{"Worker 结果持久登记", workerComplete, "INSERT INTO task_runtime.results", false},
		{"结果入口只收报告", resultHTTP, "s.Complete(", false},
		{"结果入口严格解码", resultHTTP, "decode(w, r, &b)", false},
		{"仅 FAILED 传失败码", valid, `(r.Outcome == "FAILED") != (r.Failure != nil)`, false},
		{"六位异步码边界", valid, "*r.Failure < 100000 || *r.Failure > 999999", false},
		{"员工列表不写接纳事实", list, "INSERT INTO task_runtime.results", true},
		{"员工列表不调用接纳判定", list, "resultReportAdmission(", true},
		{"员工列表读路径不确认发布", listAuthority, "func (taskReadAuthority) Confirm", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if strings.Contains(tc.source, tc.mark) == tc.ban {
				t.Fatalf("报告与接纳分离红线不符：%s / 禁止=%v", tc.mark, tc.ban)
			}
		})
	}
}
