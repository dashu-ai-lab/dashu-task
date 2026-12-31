// Package scheduler 是 dashu-scheduler 逻辑领域标识对应的同宿主领域模块。
// 它只持有计划修订、触发发生与派发意图及回执，不是独立进程或独立监听。
// 受理端口由本模块（调用方）定义，协调模块以窄端口实现，单向依赖不反转。
// 组内应用端口与外部 API 执行同一业务验证，不跳过原幂等键域或条件写。
// 本模块不写任务运行库、材料库或任何其他领域仓储，不建独立调度库。
// 权威不可用、结果未知或意图不完整一律失败关闭，不换键重发旧代次。
// 计划表、待办表与事件入口仍属评审缺口，只登记不落库、不开放外部入口。
package scheduler

import (
	"context"

	tasks "github.com/dashu-ai-lab/dashu-task/internal/task-coordinator"
)

// Acceptance 是调用方定义的进程内受理端口，由协调模块实现。
// 端口方法复用既有受理用例，组内不调用自身 HTTP，也不产生第二套连接地址。
type Acceptance interface {
	AcceptScheduled(context.Context, tasks.Principal, string, tasks.Submit) (tasks.Accepted, error)
}

// Intent 是一次发生对应的派发意图；发生键与受理键稳定绑定。
// 意图只描述受理所需的原键与提交事实，不携带凭据、令牌或敏感原文。
type Intent struct {
	OccurrenceKey string          // 原发生键，同一发生只按此键幂等受理。
	CommandKey    string          // 持久命令键，受理回执丢失时按原键查证。
	Principal     tasks.Principal // 已验真的可信主体，取自调用上下文。
	Submission    tasks.Submit    // 原提交事实，与外部 API 执行同一业务验证。
}

// Service 是同宿主计划调度领域，只通过窄端口与协调模块直连。
// 不持有数据库连接池、HTTP 客户端或独立监听配置。
type Service struct {
	port Acceptance // 由调用方定义的受理端口，缺失时按已登记依赖错误关闭。
}

// New 仅注入调用方定义的受理端口；缺端口按已登记依赖错误拒绝装配。
// 不回落本地 Mock、静态角色或演示适配器，装配成功不等于门禁放行。
func New(port Acceptance) (*Service, error) {
	if port == nil {
		return nil, tasks.PolicyDown
	}
	return &Service{port: port}, nil
}

// Dispatch 把已取得的派发资格交给协调模块受理，并返回原受理回执。
// 同发生键最多受理一次；回执未知按原键查证，不换键重发旧代次。
// 受理失败返回已登记带码错误，不伪造成功、不写成队列确空。
func (s *Service) Dispatch(ctx context.Context, intent Intent) (tasks.Accepted, error) {
	if s == nil || s.port == nil {
		return tasks.Accepted{}, tasks.PolicyDown
	}
	// 发生键、命令键与提交摘要缺一不可，避免以空键形成第二份根任务。
	if intent.OccurrenceKey == "" || intent.CommandKey == "" ||
		intent.Submission.PreviewDigest == "" {
		return tasks.Accepted{}, tasks.Invalid
	}
	// 端口调用与 HTTP 入口共用既有受理用例，幂等键域与条件写不被跳过。
	return s.port.AcceptScheduled(
		ctx, intent.Principal, intent.CommandKey, intent.Submission)
}
