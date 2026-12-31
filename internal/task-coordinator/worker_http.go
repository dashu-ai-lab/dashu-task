package taskcoordinator

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// WorkerAuthenticator verifies workload audience, instance proof and scope. It
// must not accept an employee token as a Worker credential.
type WorkerAuthenticator interface {
	AuthenticateWorker(context.Context, Credentials) (WorkerPrincipal, error)
}

const workerRuntimeAudience = "workerRuntime"

// WorkerRuntimeFact is the current workload fact from the credential authority.
// TLS proves possession of a key; it does not establish the workload scope.
// Principal contains only authority-owned coordinates, never request fields.
// CertificateProof is the base64url SHA-256 thumbprint of the leaf certificate.
type WorkerRuntimeFact struct {
	Principal                           WorkerPrincipal
	Subject, Audience, CertificateProof string
	Active                              bool
}

// WorkerRuntimeAuthority reads the authoritative credential on every request.
// It must check the validity window and revocation, without stale-cache fallback.
// It returns CredentialExpired only when expiry is known, not when the authority times out.
// It must match the verified certificate proof before disclosing credential state.
// The audience is fixed by this interface; credential exchange uses a different one.
type WorkerRuntimeAuthority interface {
	ReadWorkerRuntime(ctx context.Context, bearer, certificateProof string) (WorkerRuntimeFact, error)
}

// MTLSWorkerRuntimeAuthenticator is only for the Worker coordination routes.
// Service-to-service recovery reads use a different credential and adapter.
type MTLSWorkerRuntimeAuthenticator struct{ Authority WorkerRuntimeAuthority }

// Only the coordination HTTP mount may attach transport proof to the request context.
// Recovery routes cannot inherit that proof from headers or request parameters.
type workerTransportProofKey struct{}

func workerTransportProof(state *tls.ConnectionState) string {
	if state == nil || !state.HandshakeComplete || state.Version != tls.VersionTLS13 ||
		len(state.PeerCertificates) == 0 || state.PeerCertificates[0] == nil {
		return ""
	}
	// PeerCertificates alone does not prove verification: a permissive TLS listener can populate it.
	// Require a verified chain for that exact leaf rather than hashing a CA or a forwarded header.
	leaf := state.PeerCertificates[0]
	for _, chain := range state.VerifiedChains {
		if len(chain) > 0 && chain[0] != nil && len(leaf.Raw) > 0 && bytes.Equal(chain[0].Raw, leaf.Raw) {
			thumbprint := sha256.Sum256(leaf.Raw)
			return base64.RawURLEncoding.EncodeToString(thumbprint[:])
		}
	}
	return ""
}

func (a MTLSWorkerRuntimeAuthenticator) AuthenticateWorker(
	ctx context.Context, c Credentials,
) (WorkerPrincipal, error) {
	// Reject unauthenticated transports before forwarding a token to the authority.
	// A task delegation is an execution reference, not a workload credential.
	proof, _ := ctx.Value(workerTransportProofKey{}).(string)
	if proof == "" || c.Audience != workerRuntimeAudience || c.Bearer == "" || c.Delegation != "" {
		return WorkerPrincipal{}, Unauthorized
	}
	if a.Authority == nil {
		return WorkerPrincipal{}, PolicyDown
	}
	// Re-read revocation even when the HTTP connection and TLS handshake are reused.
	// This adapter never caches the decision or logs credential material.
	fact, err := a.Authority.ReadWorkerRuntime(ctx, c.Bearer, proof)
	if err != nil {
		// Keep only contracted auth errors and do not expose upstream diagnostics.
		var code Fault
		if errors.As(err, &code) && (code == Unauthorized || code == CredentialExpired || code == Forbidden) {
			return WorkerPrincipal{}, code
		}
		return WorkerPrincipal{}, PolicyDown
	}
	// A success from the authority is insufficient if the returned identity binds a different client.
	if !fact.Active || fact.Subject != "WORKER" || fact.Audience != workerRuntimeAudience ||
		fact.CertificateProof != proof || !fact.Principal.valid() {
		return WorkerPrincipal{}, Unauthorized
	}
	return fact.Principal, nil
}

// RecoveryAuthenticator is an explicit union: a single trusted authentication
// decision chooses the actual LOCAL device or BACKGROUND workload. Never fall
// back from one failed authentication to the other. CONFIRM is coordinator only.
type RecoveryPrincipal struct {
	Local  *Principal
	Worker *WorkerPrincipal
}
type RecoveryAuthenticator interface {
	AuthenticateRecovery(context.Context, Credentials) (RecoveryPrincipal, error)
}
type scopedHTTP func(http.ResponseWriter, *http.Request, Credentials) error

func scopedEndpoint(audience string, fn scopedHTTP) http.HandlerFunc {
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
		raw, ok := header(r, "Authorization")
		parts := strings.Fields(raw)
		d, one := header(r, "X-Task-Delegation")
		if !ok || !one || len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || (d == "" && len(r.Header.Values("X-Task-Delegation")) != 0) {
			failure(w, Unauthorized)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		c := Credentials{Bearer: parts[1], Delegation: d, Audience: audience}
		if e := fn(w, r.WithContext(ctx), c); e != nil {
			failure(w, e)
		}
	}
}
func (s *WorkerService) Mount(m *http.ServeMux, a WorkerAuthenticator) error {
	return s.mountCoordination(m, a, true)
}

// MountCoordinationPilot exposes claim/read/renew only. It requires the actual
// task coordinator, workload policy and online Identity client to be supplied.
// It does not turn a configured Identity credential into dispatch permission.
func (s *WorkerService) MountCoordinationPilot(m *http.ServeMux, identity *IdentityWorkerRuntime) error {
	if s == nil || s.task == nil || s.auth == nil || s.ttl <= 0 || identity == nil || identity.client == nil {
		return Invalid
	}
	return s.mountCoordination(m, MTLSWorkerRuntimeAuthenticator{Authority: identity}, false)
}

// MountExecutionPilot enables the event and result writes only with a result
// authority. It deliberately leaves recovery and configuration reads unmounted.
func (s *WorkerService) MountExecutionPilot(m *http.ServeMux, identity *IdentityWorkerRuntime) error {
	if s == nil || s.task == nil || s.auth == nil || s.ttl <= 0 || s.results == nil ||
		identity == nil || identity.client == nil {
		return Invalid
	}
	return s.mountCoordination(m, MTLSWorkerRuntimeAuthenticator{Authority: identity}, true)
}

func (s *WorkerService) mountCoordination(m *http.ServeMux, a WorkerAuthenticator, withResults bool) error {
	if s == nil || m == nil || a == nil {
		return Invalid
	}
	endpoint := func(fn func(http.ResponseWriter, *http.Request, WorkerPrincipal) error) http.HandlerFunc {
		authenticated := func(w http.ResponseWriter, r *http.Request, c Credentials) error {
			// Private context carries proof to the authenticator without changing the wire contract.
			ctx := context.WithValue(r.Context(), workerTransportProofKey{}, workerTransportProof(r.TLS))
			p, e := a.AuthenticateWorker(ctx, c)
			if e != nil {
				return authorityError(e)
			}
			if !p.valid() {
				return Unauthorized
			}
			return fn(w, r, p)
		}
		return scopedEndpoint(workerRuntimeAudience, authenticated)
	}
	m.HandleFunc("POST /internal/v1/worker-claims", endpoint(s.pullHTTP))
	const claim = "/internal/v1/worker-tasks/{task_id}/claims/{claim_id}"
	m.HandleFunc("GET "+claim, endpoint(s.readHTTP))
	m.HandleFunc("POST "+claim+"/renewals", endpoint(s.renewHTTP))
	if withResults && s.results != nil {
		m.HandleFunc("POST "+claim+"/events", endpoint(s.eventHTTP))
		m.HandleFunc("POST "+claim+"/results", endpoint(s.resultHTTP))
	}
	return nil
}

type runtimeCorrelationKey struct{}
type RuntimeCorrelation struct{ RequestID, Traceparent, Tracestate string }

var runtimeTraceparent = regexp.MustCompile(`^00-[0-9a-f]{32}-[0-9a-f]{16}-[0-9a-f]{2}$`)

// RuntimeAuthorizationCorrelation is available only after trusted peer authentication.
func RuntimeAuthorizationCorrelation(ctx context.Context) RuntimeCorrelation {
	c, _ := ctx.Value(runtimeCorrelationKey{}).(RuntimeCorrelation)
	return c
}
func runtimeCorrelation(r *http.Request, rid string) RuntimeCorrelation {
	c := RuntimeCorrelation{RequestID: rid}
	if v := r.Header.Values("traceparent"); len(v) == 1 && runtimeTraceparent.MatchString(v[0]) && v[0][3:35] != strings.Repeat("0", 32) && v[0][36:52] != strings.Repeat("0", 16) {
		c.Traceparent = v[0]
		if state := r.Header.Values("tracestate"); len(state) == 1 && len(state[0]) <= 512 {
			c.Tracestate = state[0]
		}
	}
	return c
}

// MountRuntimeAuthorization is deliberately separate from Worker coordination
// and recovery authentication. Only a dedicated pinned identity service peer
// may attest a holder; never mount on a proxy-terminated plaintext listener.
func (s *WorkerService) MountRuntimeAuthorization(
	m *http.ServeMux, identityProof string, source RuntimeAuthorizationSource,
) error {
	pin, e := base64.RawURLEncoding.Strict().DecodeString(identityProof)
	if m == nil || s == nil || s.task == nil || s.auth == nil || source == nil {
		return Invalid
	}
	if e != nil || len(pin) != 32 || base64.RawURLEncoding.EncodeToString(pin) != identityProof {
		return Invalid
	}
	m.HandleFunc("POST /internal/v1/worker-runtime-authorizations", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		rid, ok := header(r, "X-Request-ID")
		if !ok || !id(rid) {
			failure(w, Invalid)
			return
		}
		w.Header().Set("X-Request-ID", rid)
		if workerTransportProof(r.TLS) != identityProof ||
			len(r.Header.Values("Authorization")) != 0 || len(r.Header.Values("X-Task-Delegation")) != 0 {
			failure(w, Forbidden)
			return
		}
		if e := noQuery(r); e != nil || r.URL.ForceQuery {
			failure(w, Invalid)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
		var in RuntimeAuthorizationInput
		obj, e := decode(w, r, &in)
		if e != nil {
			failure(w, e)
			return
		}
		if e = fields(obj,
			"tenant_ref", "environment_ref", "lane_key", "worker_ref", "holder_proof_ref", "employee_id",
			"task_id", "attempt_id", "claim_id", "epoch", "effective_runtime_config_ref", "target_kind",
			"resource_ids", "audience", "credential_id", "delegation_ref", "expected_policy_revision",
		); e != nil {
			failure(w, e)
			return
		}
		// 省略 phase 才表示既有网关核验。拒绝显式空值以及 Go JSON
		// 解码器可能接受的大小写别名，避免回显与实际授权输入不一致。
		_, phaseSupplied := obj["phase"]
		if phaseSupplied != (in.Phase != "") ||
			(!phaseSupplied && len(obj) != 18) || (phaseSupplied && len(obj) != 19) {
			failure(w, Invalid)
			return
		}
		if _, ok = obj["project_ref"]; !ok {
			failure(w, missing)
			return
		}
		correlated := context.WithValue(r.Context(), runtimeCorrelationKey{}, runtimeCorrelation(r, rid))
		ctx, cancel := context.WithTimeout(correlated, 5*time.Second)
		defer cancel()
		v, e := s.CheckRuntimeAuthorization(ctx, in, source)
		if e != nil {
			failure(w, e)
			return
		}
		success(w, 200, v)
	})
	return nil
}

func (s *WorkerService) pullHTTP(w http.ResponseWriter, r *http.Request, p WorkerPrincipal) error {
	if e := noQuery(r); e != nil {
		return e
	}
	key, e := claimKey(r)
	if e != nil {
		return e
	}
	var body struct{}
	obj, e := decode(w, r, &body)
	if e != nil {
		return e
	}
	if len(obj) != 0 {
		return malformed
	}
	v, e := s.Pull(r.Context(), p, key)
	if e != nil {
		return e
	}
	success(w, 200, v)
	return nil
}
func (s *WorkerService) readHTTP(w http.ResponseWriter, r *http.Request, p WorkerPrincipal) error {
	if e := noQuery(r); e != nil {
		return e
	}
	v, e := s.Read(r.Context(), p, r.PathValue("task_id"), r.PathValue("claim_id"))
	if e != nil {
		return e
	}
	success(w, 200, v)
	return nil
}
func (s *WorkerService) renewHTTP(w http.ResponseWriter, r *http.Request, p WorkerPrincipal) error {
	if e := noQuery(r); e != nil {
		return e
	}
	key, e := claimKey(r)
	if e != nil {
		return e
	}
	var body struct {
		Epoch int64 `json:"epoch"`
	}
	obj, e := decode(w, r, &body)
	if e != nil {
		return e
	}
	if e = fields(obj, "epoch"); e != nil {
		return e
	}
	v, e := s.Renew(r.Context(), p, key, r.PathValue("task_id"), r.PathValue("claim_id"), body.Epoch)
	if e != nil {
		return e
	}
	success(w, 200, v)
	return nil
}
func (s *WorkerService) eventHTTP(w http.ResponseWriter, r *http.Request, p WorkerPrincipal) error {
	if e := noQuery(r); e != nil {
		return e
	}
	k, e := claimKey(r)
	if e != nil {
		return e
	}
	var b struct {
		Event ClaimEvent `json:"event"`
	}
	obj, e := decode(w, r, &b)
	if e != nil {
		return e
	}
	if e = fields(obj, "event"); e != nil {
		return e
	}
	var inner map[string]json.RawMessage
	if json.Unmarshal(obj["event"], &inner) != nil {
		return malformed
	}
	if e = fields(inner, "event_id", "epoch", "sequence", "type", "summary"); e != nil {
		return e
	}
	v, e := s.RecordEvent(r.Context(), p, k, r.PathValue("task_id"), r.PathValue("claim_id"), b.Event)
	if e != nil {
		return e
	}
	success(w, 200, v)
	return nil
}
func (s *WorkerService) resultHTTP(w http.ResponseWriter, r *http.Request, p WorkerPrincipal) error {
	if e := noQuery(r); e != nil {
		return e
	}
	k, e := claimKey(r)
	if e != nil {
		return e
	}
	var b Result
	obj, e := decode(w, r, &b)
	if e != nil {
		return e
	}
	if e = fields(obj, "epoch", "outcome", "artifact_refs"); e != nil {
		return e
	}
	if v, ok := obj["failure_code"]; ok && string(v) == "null" {
		return malformed
	}
	v, e := s.Complete(r.Context(), p, k, r.PathValue("task_id"), r.PathValue("claim_id"), b)
	if e != nil {
		return e
	}
	success(w, 200, v)
	return nil
}
func validateRecovery(p RecoveryPrincipal) error {
	if (p.Local == nil) == (p.Worker == nil) {
		return Unauthorized
	}
	if p.Local != nil && !p.Local.valid() {
		return Unauthorized
	}
	if p.Worker != nil && !p.Worker.valid() {
		return Unauthorized
	}
	return nil
}

// WorkerExecutionReadCredentials derives its transport proof from verified
// TLS and its claim coordinates from the requested operation. The authority
// must match the entire claim and route-specific audience to the live credential.
type WorkerExecutionReadCredentials struct {
	Bearer, Audience, CertificateProof string
	Task, Attempt, Claim               string
	Epoch                              int64
}

type WorkerExecutionReadAuthenticator interface {
	AuthenticateWorkerExecutionRead(context.Context, WorkerExecutionReadCredentials) (WorkerPrincipal, error)
}

type executionReadAdapter struct {
	auth WorkerExecutionReadAuthenticator
}
type executionReadContextKey struct{}

func (a executionReadAdapter) AuthenticateRecovery(ctx context.Context, c Credentials) (RecoveryPrincipal, error) {
	v, _ := ctx.Value(executionReadContextKey{}).(WorkerExecutionReadCredentials)
	if v.CertificateProof == "" || c.Delegation != "" || c.Bearer == "" ||
		(c.Audience != "taskRecovery" && (c.Audience != "runtimeRead" || c.RuntimePhase != "EXECUTE")) {
		return RecoveryPrincipal{}, Unauthorized
	}
	if v.Task == "" || v.Attempt == "" || v.Claim == "" {
		return RecoveryPrincipal{}, missing
	}
	if !id(v.Task) || !id(v.Attempt) || !id(v.Claim) || v.Epoch < 1 || v.Epoch > maxEpoch {
		return RecoveryPrincipal{}, Invalid
	}
	v.Bearer, v.Audience = c.Bearer, c.Audience
	p, err := a.auth.AuthenticateWorkerExecutionRead(ctx, v)
	if err != nil {
		return RecoveryPrincipal{}, err
	}
	return RecoveryPrincipal{Worker: &p}, nil
}

// MountWorkerExecutionReads exposes only the two Worker readback routes. In
// particular it neither accepts employee delegation nor enables CONFIRM.
func (s *WorkerService) MountWorkerExecutionReads(m *http.ServeMux, auth WorkerExecutionReadAuthenticator) error {
	if s == nil || s.task == nil || m == nil || auth == nil {
		return Invalid
	}
	a := executionReadAdapter{auth: auth}
	m.HandleFunc("GET /internal/v1/tasks/{task_id}/attempts/{attempt_id}/execution-binding", s.recoveryBinding(a))
	m.HandleFunc("GET /internal/v1/runtime-configs/{config_id}/versions/{version_id}", s.recoveryConfig(a))
	return nil
}

func workerReadContext(r *http.Request, task, attempt, claim string, epoch int64) context.Context {
	return context.WithValue(r.Context(), executionReadContextKey{}, WorkerExecutionReadCredentials{
		CertificateProof: workerTransportProof(r.TLS), Task: task, Attempt: attempt, Claim: claim, Epoch: epoch,
	})
}

func (s *WorkerService) recoveryBinding(a RecoveryAuthenticator) http.HandlerFunc {
	return scopedEndpoint("taskRecovery", func(w http.ResponseWriter, r *http.Request, c Credentials) error {
		q, e := url.ParseQuery(r.URL.RawQuery)
		if e != nil {
			return Invalid
		}
		if q.Get("claim_id") == "" || q.Get("epoch") == "" {
			return missing
		}
		if len(q) != 2 || len(q["claim_id"]) != 1 || len(q["epoch"]) != 1 {
			return Invalid
		}
		epoch, e := strconv.ParseInt(q.Get("epoch"), 10, 64)
		if e != nil || epoch < 1 || epoch > maxEpoch || !id(q.Get("claim_id")) {
			return Invalid
		}
		ctx := workerReadContext(r, r.PathValue("task_id"), r.PathValue("attempt_id"), q.Get("claim_id"), epoch)
		p, e := a.AuthenticateRecovery(ctx, c)
		if e != nil {
			return authorityError(e)
		}
		if e = validateRecovery(p); e != nil {
			return e
		}
		if p.Local != nil {
			return s.task.bindingHTTP(w, r, *p.Local)
		}
		v, _, e := s.ReadBinding(r.Context(), *p.Worker, r.PathValue("task_id"), r.PathValue("attempt_id"), q.Get("claim_id"), epoch)
		if e != nil {
			return e
		}
		success(w, 200, v)
		return nil
	})
}
func (s *WorkerService) recoveryConfig(a RecoveryAuthenticator) http.HandlerFunc {
	return scopedEndpoint("runtimeRead", func(w http.ResponseWriter, r *http.Request, c Credentials) error {
		q, e := url.ParseQuery(r.URL.RawQuery)
		if e != nil {
			return Invalid
		}
		for k, v := range q {
			if len(v) != 1 || (k != "digest" && k != "phase" && k != "task_id" && k != "attempt_id" && k != "claim_id" && k != "epoch") {
				return Invalid
			}
		}
		c.RuntimePhase = q.Get("phase")
		if c.RuntimePhase == "" || q.Get("digest") == "" {
			return missing
		}
		if c.RuntimePhase != "CONFIRM" && c.RuntimePhase != "EXECUTE" {
			return Invalid
		}
		epoch, epochErr := strconv.ParseInt(q.Get("epoch"), 10, 64)
		if epochErr != nil {
			epoch = 0
		}
		ctx := workerReadContext(r, q.Get("task_id"), q.Get("attempt_id"), q.Get("claim_id"), epoch)
		p, e := a.AuthenticateRecovery(ctx, c)
		if e != nil {
			return authorityError(e)
		}
		if e = validateRecovery(p); e != nil {
			return e
		}
		if p.Local != nil {
			return s.task.configHTTP(w, r, *p.Local)
		}
		if c.RuntimePhase != "EXECUTE" {
			return Forbidden
		}
		for _, k := range []string{"task_id", "attempt_id", "claim_id", "epoch"} {
			if q.Get(k) == "" {
				return missing
			}
		}
		ref := Ref{r.PathValue("config_id"), r.PathValue("version_id"), q.Get("digest")}
		if epochErr != nil || epoch < 1 || epoch > maxEpoch || !ref.valid() || len(q) != 6 {
			return Invalid
		}
		// 配置读取使用自身的 Worker 动作与精确任务授权，不借用执行绑定读取权限。
		b, v, e := s.readExecution(r.Context(), *p.Worker,
			q.Get("task_id"), q.Get("attempt_id"), q.Get("claim_id"), epoch, workerConfigReadAction)
		if e != nil {
			return e
		}
		if b.Config != ref {
			return Conflict
		}
		// 独立受众、EXECUTE 设备证明、锁版原值与现时阻断由集中判定复核。
		if e = executionBindingRead(ExecutionBindingFacts{
			Audience: audienceRuntimeRead, Phase: c.RuntimePhase,
			DeviceProof: p.Worker.valid(), ExecuteRead: true,
			LockedVersion: true, AcceptBefore: true,
		}); e != nil {
			return e
		}
		success(w, 200, v)
		return nil
	})
}
