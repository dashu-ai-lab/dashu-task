package taskcoordinator

// 本文件集中实现公共线规的传输层收口，不承载领域判定，也不注册候选路由。
// 405 是协议层例外：无正文、必带 Allow、X-Request-ID 与 Cache-Control: no-store，
// 不自行登记 405 编号；401 的挑战头与 201/202 的 Location 也在此统一保证。
// 契约状态以正式主分册与公共约定为准，代码只作适配，不反推规范。
// 静态一致性、实际装配与协议冻结分层标注，互不提级为联签或放行证据。
// 201/202 的 Location 由集中函数保证，不在各入口散落设置。
// 受理回执只表示持久受理，不推进任务终态、不改快照水位。

import "net/http"

// PublicWire 把私有宿主的公共响应头集中到单一入口，含 mux 产生的 405。
// 请求号合法时沿用调用方值以便追踪，缺失或重复时服务端生成唯一值。
// 请求号只作链路追踪，不参与身份、受众或领域动作判定。
// 唯一请求号由服务端生成，重复头不拼接、不回落到任一自报值。
func PublicWire(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rid, ok := header(r, "X-Request-ID")
		if !ok || !id(rid) {
			var e error
			rid, e = newID()
			if e != nil {
				failure(w, Internal)
				return
			}
			// 只注入追踪头，不注入租户、主体、泳道或受众等授权事实。
			r = r.Clone(r.Context())
			r.Header.Set("X-Request-ID", rid)
		}
		w.Header().Set("X-Request-ID", rid)
		next.ServeHTTP(&publicWriter{ResponseWriter: w}, r)
	})
}

// publicWriter 统一 no-store 并丢弃 405 的协议层明文正文。
// Allow 由路由层按实际支持的方法给出，包装器不伪造方法列表。
type publicWriter struct {
	http.ResponseWriter      // 被包装的真实响应写入器，公共头在其上统一收口。
	suppressed          bool // 405 协议层例外标记，为真时丢弃明文正文。
}

// WriteHeader 统一在写状态前落 no-store，并按协议层例外收口 405。
// 401 的 Bearer 挑战头由三字段信封的响应函数按真实状态设置。
func (w *publicWriter) WriteHeader(status int) {
	if status == http.StatusMethodNotAllowed {
		// 405 无正文，不保留路由层的 text/plain 声明。
		w.suppressed = true
		w.Header().Del("Content-Type")
	}
	w.Header().Set("Cache-Control", "no-store")
	w.ResponseWriter.WriteHeader(status)
}

// Write 只放行非协议层例外的正文，保持调用方写入长度语义。
func (w *publicWriter) Write(p []byte) (int, error) {
	// 405 按公共约定无正文，吞掉路由层明文但保持下游写入语义。
	if w.suppressed {
		return len(p), nil
	}
	return w.ResponseWriter.Write(p)
}

// created 集中 201 的 Location 与三字段信封，缺持久对象地址即失败关闭。
// 201 只指向新创建的持久对象，不用受理操作入口替代。
// 缺 Location 时按已登记内部码失败关闭，不自行编号或补造地址。
func created(w http.ResponseWriter, location string, v any) {
	if location == "" {
		failure(w, Internal)
		return
	}
	w.Header().Set("Location", location)
	success(w, http.StatusCreated, v)
}

// accepted 集中 202 的 Location 与三字段信封；202 只表示持久受理。
// Location 指向操作权威查询入口，不把 operation_id 当作 task_id。
// 202 不宣称执行完成或审批通过，回执仍走三字段信封。
func accepted(w http.ResponseWriter, location string, v any) {
	if location == "" {
		failure(w, Internal)
		return
	}
	w.Header().Set("Location", location)
	success(w, http.StatusAccepted, v)
}
