package main

// main 只做 Load／Validate／assemble 三段启动，不写业务事实、不注册候选路由。
// 拒绝启动与装配失败都同时记录已登记错误码与可安全展示的错误描述。
// 原因链、证书内容与秘密引用不进入日志；失败即退出，不降级装配。
// 监听使用已装配的 TLS 配置，不额外读取证书路径或生成临时凭据。
// 启动成功只证明可装配，不解除 GATE_PENDING、不签发放行证据。

import (
	"errors"
	"log"
	"net/http"
	"os"

	tasks "github.com/dashu-ai-lab/dashu-task/internal/task-coordinator"
)

// codeAndMessage 从已登记带码错误同时取码与可安全展示描述。
// 未知编号收敛为内部错误码，不从错误文案猜测编号。
// 错误描述只含安全类别，不披露对象存在性或上游错误详情。
// 异常返回必须同时带错误码与错误描述，不把原因链写进响应正文。
// 传输层只做取码映射，层间沿用具名带码错误，不新造第二套框架。
func codeAndMessage(err error) (tasks.Fault, string) {
	var fault tasks.Fault
	if !errors.As(err, &fault) {
		fault = tasks.Internal
	}
	code := fault.Code()
	return code, code.Describe()
}

// main 打印码与描述后以非零码退出，不输出秘密或原因链。
func main() {
	if err := run(); err != nil {
		code, message := codeAndMessage(err)
		log.Printf("宿主启动失败 code=%d message=%s", code, message)
		os.Exit(1)
	}
}

// run 完成校验与装配并进入私有 TLS 监听；装配通过不等于放行。
// 监听终止按已登记依赖错误返回，不把服务关闭视为异常放行。
func run() error {
	cfg := Load()
	// 强校验失败即拒绝启动，不回落试点或内存 fixture。
	if err := Validate(cfg); err != nil {
		return err
	}
	// 真实适配器由调用方注入；空注入按权威不可用失败关闭。
	server, closeFn, err := assemble(cfg, External{})
	if err != nil {
		return err
	}
	defer closeFn()
	// 证书已在 TLSConfig 内装配，参数留空避免二次读取路径。
	if err := server.ListenAndServeTLS("", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return tasks.PolicyDown
	}
	return nil
}
