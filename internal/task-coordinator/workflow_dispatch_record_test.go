package taskcoordinator

import (
	"strings"
	"testing"
	"time"
)

func TestOriginalDispatchScope(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	now := time.Unix(1, 0).UTC()
	base := originalDispatch{
		Tenant: "tenant", Environment: "test", Employee: "employee", Grant: "grant",
		Task: "task", Attempt: "attempt", Subject: "engine", Workflow: "workflow", Version: "v1",
		Purpose: "DEBUG", Definition: digest, Manifest: digest, Input: "snapshot", ExpiresAt: now, Deadline: now,
	}
	for _, tc := range []struct {
		name string
		edit func(*originalDispatch)
		want bool
	}{
		{"调试可不带发布引用", func(*originalDispatch) {}, true},
		{"发布须绑定原发布引用", func(d *originalDispatch) { d.Purpose, d.Release = "RELEASE", "release" }, true},
		{"发布缺少原发布引用", func(d *originalDispatch) { d.Purpose = "RELEASE" }, false},
		{"调试禁止携带发布引用", func(d *originalDispatch) { d.Release = "release" }, false},
		{"拒绝控制字符", func(d *originalDispatch) { d.Tenant = "te\x00nant" }, false},
		{"拒绝无效清单摘要", func(d *originalDispatch) { d.Manifest = "invalid" }, false},
		{"缺少截止时间", func(d *originalDispatch) { d.Deadline = time.Time{} }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dispatch := base
			tc.edit(&dispatch)
			if got := dispatch.valid(); got != tc.want {
				t.Fatalf("派发绑定校验结果为 %t，预期 %t", got, tc.want)
			}
		})
	}
}
