package taskcoordinator

// 本文件把计划调度领域定义的进程内受理端口接到既有受理用例。
// 协调模块不反向依赖调度模块，端口按方法签名结构化满足。
// 组内直连与外部 HTTP 入口执行同一业务验证、原幂等键域与条件写。
// 不新增监听、不写其他领域仓储、不调用自身 HTTP。

import "context"

// ScheduleAcceptance 是同宿主进程内受理端口的窄实现，只持有根服务。
// 不持有连接池、HTTP 客户端或独立监听配置。
type ScheduleAcceptance struct {
	service *Service // 已装配的根服务，受理复用其原有事务与复核边界。
}

// NewScheduleAcceptance 只接受完整装配的根服务，缺项带已登记码拒绝。
func NewScheduleAcceptance(service *Service) (ScheduleAcceptance, error) {
	if service == nil {
		return ScheduleAcceptance{}, Invalid
	}
	return ScheduleAcceptance{service: service}, nil
}

// AcceptScheduled 复用 Start 的受理用例，不另开一条宽松受理路径。
// 原键与提交摘要原样传入，预览、授权、预算复核与事务边界均不跳过。
// 结果未知按原键查证的责任由调用方保留，本方法不换键或补发。
func (a ScheduleAcceptance) AcceptScheduled(
	ctx context.Context, p Principal, key string, sub Submit,
) (Accepted, error) {
	if a.service == nil {
		return Accepted{}, PolicyDown
	}
	return a.service.Start(ctx, p, key, sub)
}
