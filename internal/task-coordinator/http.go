package taskcoordinator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Credentials are passed to the live identity adapter. No client header is an
// authoritative tenant, employee, device or lane claim by itself.
// RuntimePhase is a requested authentication context, not a trusted permission.
// For runtimeRead, the adapter must distinguish CONFIRM (coordinator only) from
// EXECUTE (identity/gateway with proof of the actual device).
type Credentials struct{ Bearer, Delegation, Audience, RuntimePhase string }
type Authenticator interface {
	Authenticate(context.Context, Credentials) (Principal, error)
}

const malformed Fault = 400001
const missing Fault = 400002

type httpEndpoint func(http.ResponseWriter, *http.Request, Principal) error

func (s *Service) Mount(m *http.ServeMux, a Authenticator) error {
	return s.mount(m, a, nil, nil)
}

// MountWithWorker installs the separate workload routes plus the explicitly
// authenticated LOCAL/Worker recovery union on the existing shared paths.
func (s *Service) MountWithWorker(m *http.ServeMux, a Authenticator, worker *WorkerService, wa WorkerAuthenticator, ra RecoveryAuthenticator) error {
	if worker == nil || worker.task != s || wa == nil || ra == nil {
		return Invalid
	}
	if e := s.mount(m, a, worker, ra); e != nil {
		return e
	}
	return worker.Mount(m, wa)
}

// MountTaskBFF installs only the full Control Plane task contract. The
// deployment cannot accidentally expose a four-route acceptance slice or the
// runtime resolution, recovery, and workload interfaces on this listener.
func (s *Service) MountTaskBFF(m *http.ServeMux, a Authenticator) error {
	if s == nil || m == nil || a == nil || s.leases == nil || s.results == nil {
		return Invalid
	}
	s.mountTaskRoutes(m, a)
	return nil
}

func (s *Service) mountTaskRoutes(m *http.ServeMux, a Authenticator) {
	m.HandleFunc("POST /internal/v1/task-drafts/preview", endpoint(a, taskBFFAudience, s.previewHTTP))
	m.HandleFunc("POST /internal/v1/tasks", endpoint(a, taskBFFAudience, s.startHTTP))
	if s.continuationPilot {
		// 仅在显式隔离试点中装配，普通受管服务仍保持原路由集合。
		m.HandleFunc("POST /internal/v1/tasks/{task_id}/continuations",
			endpoint(a, taskBFFAudience, s.startHTTP))
	}
	m.HandleFunc("GET /internal/v1/tasks", endpoint(a, taskBFFAudience, s.listTasksHTTP))
	m.HandleFunc("GET /internal/v1/tasks/{task_id}", endpoint(a, taskBFFAudience, s.taskHTTP))
	m.HandleFunc("GET /internal/v1/task-operations/{operation_id}", endpoint(a, taskBFFAudience, s.operationHTTP))
	if s.leases != nil {
		m.HandleFunc("POST /internal/v1/tasks/{task_id}/claims", endpoint(a, taskBFFAudience, s.claimHTTP))
		m.HandleFunc("GET /internal/v1/tasks/{task_id}/claims/{claim_id}", endpoint(a, taskBFFAudience, s.getClaimHTTP))
		m.HandleFunc("POST /internal/v1/tasks/{task_id}/claims/{claim_id}/renewals", endpoint(a, taskBFFAudience, s.renewHTTP))
	}
	if s.results != nil {
		m.HandleFunc("POST /internal/v1/tasks/{task_id}/cancellations", endpoint(a, taskBFFAudience, s.cancelHTTP))
		m.HandleFunc("POST /internal/v1/tasks/{task_id}/claims/{claim_id}/events", endpoint(a, taskBFFAudience, s.eventHTTP))
		m.HandleFunc("POST /internal/v1/tasks/{task_id}/claims/{claim_id}/results", endpoint(a, taskBFFAudience, s.resultHTTP))
		m.HandleFunc("GET /internal/v1/tasks/{task_id}/events", endpoint(a, taskBFFAudience, s.eventsHTTP))
	}
}

func (s *Service) mount(m *http.ServeMux, a Authenticator, worker *WorkerService, recovery RecoveryAuthenticator) error {
	if m == nil || a == nil {
		return Invalid
	}
	s.mountTaskRoutes(m, a)
	m.HandleFunc("POST /internal/v1/runtime-config-resolutions", endpoint(a, "runtimeResolver", s.resolveHTTP))
	if worker == nil {
		m.HandleFunc("GET /internal/v1/runtime-configs/{config_id}/versions/{version_id}", endpoint(a, "runtimeRead", s.configHTTP))
	} else {
		m.HandleFunc("GET /internal/v1/runtime-configs/{config_id}/versions/{version_id}", worker.recoveryConfig(recovery))
	}
	if s.leases != nil {
		if worker == nil {
			m.HandleFunc("GET /internal/v1/tasks/{task_id}/attempts/{attempt_id}/execution-binding", endpoint(a, "taskRecovery", s.bindingHTTP))
		} else {
			m.HandleFunc("GET /internal/v1/tasks/{task_id}/attempts/{attempt_id}/execution-binding", worker.recoveryBinding(recovery))
		}
	}
	return nil
}
func header(r *http.Request, k string) (string, bool) {
	v := r.Header.Values(k)
	if len(v) > 1 {
		return "", false
	}
	if len(v) == 0 {
		return "", true
	}
	return v[0], true
}
func requestCredentials(r *http.Request, audience string) (Credentials, bool) {
	raw, ok := header(r, "Authorization")
	parts := strings.Fields(raw)
	d, one := header(r, "X-Task-Delegation")
	if !ok || !one || len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") ||
		(d == "" && len(r.Header.Values("X-Task-Delegation")) != 0) {
		return Credentials{}, false
	}
	return Credentials{Bearer: parts[1], Delegation: d, Audience: audience}, true
}

func endpoint(a Authenticator, audience string, fn httpEndpoint) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		rid, ok := header(r, "X-Request-ID")
		if !ok || !id(rid) {
			var e error
			rid, e = newID()
			if e != nil {
				failure(w, Internal)
				return
			}
		}
		w.Header().Set("X-Request-ID", rid)
		credentials, ok := requestCredentials(r, audience)
		if !ok {
			failure(w, Unauthorized)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		if audience == "runtimeRead" {
			q, err := url.ParseQuery(r.URL.RawQuery)
			if err != nil || len(q["phase"]) > 1 {
				failure(w, Invalid)
				return
			}
			credentials.RuntimePhase = q.Get("phase")
			if credentials.RuntimePhase == "" {
				failure(w, missing)
				return
			}
			if credentials.RuntimePhase != "CONFIRM" && credentials.RuntimePhase != "EXECUTE" {
				failure(w, Invalid)
				return
			}
		}
		p, e := a.Authenticate(ctx, credentials)
		if e != nil {
			failure(w, authorityError(e))
			return
		}
		if !p.valid() {
			failure(w, Unauthorized)
			return
		}
		if e = fn(w, r.WithContext(ctx), p); e != nil {
			failure(w, e)
		}
	}
}
func response(w http.ResponseWriter, status int, code Fault, msg string, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(struct {
		Code    Fault  `json:"code"`
		Message string `json:"message"`
		Data    any    `json:"data"`
	}{code, msg, data})
}
func failure(w http.ResponseWriter, e error) {
	var f Fault
	if !errors.As(e, &f) {
		f = Internal
	}
	// Preserve the distinction between rejected credentials and confirmed expiry.
	messages := map[Fault]string{
		malformed: "请求结构不合法", missing: "缺必填参数或请求头", Invalid: "参数值不合法",
		Unauthorized: "未认证", CredentialExpired: "凭据已过期", Forbidden: "无权访问",
		NotFound: "对象不存在或不可见", Conflict: "状态冲突", KeyConflict: "幂等键参数冲突",
		Internal: "内部错误", PolicyDown: "权威依赖不可用", Unknown: "结果未知",
	}
	msg, ok := messages[f]
	if !ok {
		f = Internal
		msg = messages[f]
	}
	if f == Unauthorized || f == CredentialExpired {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	response(w, int(f)/1000, f, msg, nil)
}
func success(w http.ResponseWriter, status int, v any) { response(w, status, 0, "success", v) }

// Reject duplicate keys, case-folded aliases, excessive nesting and trailing values.
func scan(d *json.Decoder, depth int) error {
	if depth > 16 {
		return malformed
	}
	v, e := d.Token()
	if e != nil {
		return malformed
	}
	switch v {
	case json.Delim('{'):
		seen := map[string]bool{}
		for d.More() {
			k, e := d.Token()
			s, ok := k.(string)
			if e != nil || !ok || seen[s] || s != strings.ToLower(s) {
				return malformed
			}
			seen[s] = true
			if e = scan(d, depth+1); e != nil {
				return e
			}
		}
	case json.Delim('['):
		for d.More() {
			if e = scan(d, depth+1); e != nil {
				return e
			}
		}
	default:
		return nil
	}
	if _, e = d.Token(); e != nil {
		return malformed
	}
	return nil
}
func decode(w http.ResponseWriter, r *http.Request, dst any) (map[string]json.RawMessage, error) {
	ct, ok := header(r, "Content-Type")
	mt, _, e := mime.ParseMediaType(ct)
	if !ok || e != nil || mt != "application/json" {
		return nil, malformed
	}
	raw, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
	if e != nil || !utf8.Valid(raw) {
		return nil, malformed
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if e = scan(d, 0); e != nil {
		return nil, e
	}
	if _, e = d.Token(); e != io.EOF {
		return nil, malformed
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		return nil, malformed
	}
	d = json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(dst) != nil {
		return nil, malformed
	}
	return obj, nil
}
func fields(obj map[string]json.RawMessage, names ...string) error {
	for _, k := range names {
		v, ok := obj[k]
		if !ok {
			return missing
		}
		if string(v) == "null" {
			return malformed
		}
	}
	return nil
}
func inputFields(raw json.RawMessage) error {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		return malformed
	}
	if e := fields(obj, "kind", "instruction", "material_refs", "execution_mode", "runtime_config_ref", "runtime_resources"); e != nil {
		return e
	}
	if v, ok := obj["project_ref"]; ok && string(v) == "null" {
		return malformed
	}
	return nil
}
func noQuery(r *http.Request) error {
	if r.URL.RawQuery != "" {
		return Invalid
	}
	return nil
}
func (s *Service) previewHTTP(w http.ResponseWriter, r *http.Request, p Principal) error {
	if e := noQuery(r); e != nil {
		return e
	}
	var b struct {
		Input        Input         `json:"input"`
		Continuation *Continuation `json:"continuation"`
	}
	obj, e := decode(w, r, &b)
	if e != nil {
		return e
	}
	if e = fields(obj, "input"); e != nil {
		return e
	}
	if e = inputFields(obj["input"]); e != nil {
		return e
	}
	if raw, ok := obj["continuation"]; ok {
		if string(raw) == "null" {
			return malformed
		}
		if !s.continuationPilot {
			return PolicyDown
		}
	}
	v, e := s.preview(r.Context(), p, b.Input, b.Continuation)
	if e != nil {
		return e
	}
	success(w, 200, v)
	return nil
}
func (s *Service) startHTTP(w http.ResponseWriter, r *http.Request, p Principal) error {
	if e := noQuery(r); e != nil {
		return e
	}
	k, ok := header(r, "Idempotency-Key")
	if !ok {
		return Invalid
	}
	if k == "" {
		return missing
	}
	var b struct {
		Submission Submit `json:"submission"`
		Artifacts  []Ref  `json:"artifact_refs"`
	}
	obj, e := decode(w, r, &b)
	if e != nil {
		return e
	}
	if e = fields(obj, "submission"); e != nil {
		return e
	}
	var cont *Continuation
	if parent := r.PathValue("task_id"); parent != "" {
		if !s.continuationPilot {
			return PolicyDown
		}
		if e = fields(obj, "artifact_refs"); e != nil {
			return e
		}
		cont = &Continuation{Parent: parent, Artifacts: b.Artifacts}
	} else if _, present := obj["artifact_refs"]; present {
		return Invalid
	}
	var sub map[string]json.RawMessage
	if json.Unmarshal(obj["submission"], &sub) != nil {
		return malformed
	}
	if e = fields(sub, "input", "preview_digest"); e != nil {
		return e
	}
	if e = inputFields(sub["input"]); e != nil {
		return e
	}
	credentials, _ := requestCredentials(r, taskBFFAudience) // The route has already authenticated these headers.
	v, e := s.accept(r.Context(), p, k, b.Submission, credentials, cont)
	if e != nil {
		return e
	}
	w.Header().Set("Location", "/internal/v1/task-operations/"+v.Operation)
	success(w, 202, v)
	return nil
}
func (s *Service) taskHTTP(w http.ResponseWriter, r *http.Request, p Principal) error {
	if e := noQuery(r); e != nil {
		return e
	}
	v, e := s.GetTask(r.Context(), p, r.PathValue("task_id"))
	if e != nil {
		return e
	}
	success(w, 200, v)
	return nil
}
func (s *Service) operationHTTP(w http.ResponseWriter, r *http.Request, p Principal) error {
	if e := noQuery(r); e != nil {
		return e
	}
	v, e := s.GetOperation(r.Context(), p, r.PathValue("operation_id"))
	if e != nil {
		return e
	}
	success(w, 200, v)
	return nil
}
func (s *Service) resolveHTTP(w http.ResponseWriter, r *http.Request, p Principal) error {
	if e := noQuery(r); e != nil {
		return e
	}
	var b ResolutionInput
	obj, e := decode(w, r, &b)
	if e != nil {
		return e
	}
	if e = fields(obj, "runtime_config_ref", "runtime_resources", "engine", "execution_mode"); e != nil {
		return e
	}
	if _, ok := obj["project_ref"]; !ok {
		return missing
	}
	v, e := s.Resolve(r.Context(), p, b)
	if e != nil {
		return e
	}
	success(w, 200, v)
	return nil
}
func (s *Service) configHTTP(w http.ResponseWriter, r *http.Request, p Principal) error {
	q, e := url.ParseQuery(r.URL.RawQuery)
	if e != nil {
		return Invalid
	}
	for k, v := range q {
		if len(v) != 1 || (k != "digest" && k != "phase" && k != "task_id" && k != "attempt_id" && k != "claim_id" && k != "epoch") {
			return Invalid
		}
	}
	if q.Get("digest") == "" || q.Get("phase") == "" {
		return missing
	}
	if q.Get("phase") == "EXECUTE" {
		for _, k := range []string{"task_id", "attempt_id", "claim_id", "epoch"} {
			if q.Get(k) == "" {
				return missing
			}
		}
		epoch, err := strconv.ParseInt(q.Get("epoch"), 10, 64)
		if err != nil || epoch < 1 || epoch > maxEpoch {
			return Invalid
		}
		v, err := s.ReadExecutionConfig(r.Context(), p, Ref{r.PathValue("config_id"), r.PathValue("version_id"), q.Get("digest")}, q.Get("task_id"), q.Get("attempt_id"), q.Get("claim_id"), epoch)
		if err != nil {
			return err
		}
		success(w, 200, v)
		return nil
	}
	if q.Get("phase") != "CONFIRM" || len(q) != 2 {
		return Invalid
	}
	v, e := s.ConfirmConfig(r.Context(), p, Ref{r.PathValue("config_id"), r.PathValue("version_id"), q.Get("digest")})
	if e != nil {
		return e
	}
	success(w, 200, v)
	return nil
}
