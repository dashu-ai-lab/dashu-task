package taskcoordinator

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"time"
	"unicode/utf8"
)

const taskBFFAudience = "taskBff"

// PilotIdentity 保留仅允许 loopback 的历史试点适配器和任务来源登记能力。
type PilotIdentity struct{ *IdentityVerifier }

// IdentityVerifier 只在线验证 taskBff，不能登记任务来源或签发凭据。
// 租户、环境和 lane 均由部署配置绑定，不从调用方标头取值。
type IdentityVerifier struct {
	origin, tenant, environment, lane string
	client                            *http.Client
}

var _ Authenticator = (*IdentityVerifier)(nil)

func NewPilotIdentity(
	origin, tenant, environment, lane string, ca []byte, cert tls.Certificate,
) (*PilotIdentity, error) {
	u, err := url.Parse(origin)
	if err != nil || !net.ParseIP(u.Hostname()).IsLoopback() {
		return nil, Invalid
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return nil, Invalid
	}
	verifier, err := NewIdentityVerifier(origin, tenant, environment, lane, roots, cert)
	if err != nil {
		return nil, err
	}
	return &PilotIdentity{verifier}, nil
}

// NewIdentityVerifier 仅接受部署指定的 HTTPS origin、信任根和任务验证专用证书。
// 使用 TLS 1.3 并校验端点，不读取环境代理、不跟随重定向，也不缓存验证结果。
func NewIdentityVerifier(
	origin, tenant, environment, lane string, roots *x509.CertPool, cert tls.Certificate,
) (*IdentityVerifier, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || origin != "https://"+u.Host ||
		!id(tenant) || !id(environment) || !id(lane) || roots == nil ||
		len(cert.Certificate) == 0 || cert.PrivateKey == nil {
		return nil, Invalid
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{
		MinVersion: tls.VersionTLS13, RootCAs: roots.Clone(), Certificates: []tls.Certificate{cert},
	}, TLSHandshakeTimeout: 2 * time.Second, ResponseHeaderTimeout: 4 * time.Second,
		IdleConnTimeout: 30 * time.Second, DisableCompression: true}
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &IdentityVerifier{origin, tenant, environment, lane, client}, nil
}

// CloseIdleConnections 在宿主停止时释放此验证客户端的空闲连接。
func (p *IdentityVerifier) CloseIdleConnections() { p.client.CloseIdleConnections() }

// Authenticate 仅接受 Identity 对当前租户、环境和受众做出的实时验证结果。
func (p *IdentityVerifier) Authenticate(ctx context.Context, c Credentials) (Principal, error) {
	if p == nil || p.client == nil {
		return Principal{}, PolicyDown
	}
	if c.Audience != taskBFFAudience || len(c.Bearer) != 43 || len(c.Delegation) == 0 || len(c.Delegation) > 4096 {
		return Principal{}, Unauthorized
	}
	body, _ := json.Marshal(map[string]string{
		"audience": taskBFFAudience, "service_token": c.Bearer, "delegation": c.Delegation,
	})
	q, e := http.NewRequestWithContext(ctx, http.MethodPost,
		p.origin+"/internal/v1/identity/task-bff-credential-verifications", bytes.NewReader(body))
	if e != nil {
		return Principal{}, PolicyDown
	}
	// 验证请求携带凭据，不允许传输层重新构造请求体。
	q.GetBody = nil
	q.Header.Set("Content-Type", "application/json")
	res, e := p.client.Do(q)
	if e != nil {
		return Principal{}, PolicyDown
	}
	defer res.Body.Close()
	media, _, e := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if e != nil || media != "application/json" {
		return Principal{}, PolicyDown
	}
	raw, e := io.ReadAll(io.LimitReader(res.Body, 8193))
	if e != nil || len(raw) > 8192 {
		return Principal{}, PolicyDown
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if scan(d, 0) != nil {
		return Principal{}, PolicyDown
	}
	if _, e = d.Token(); e != io.EOF {
		return Principal{}, PolicyDown
	}
	var out struct {
		Code    *int   `json:"code"`
		Message string `json:"message"`
		Data    *struct {
			Session         string    `json:"session_id"`
			Employee        string    `json:"employee_id"`
			Tenant          string    `json:"tenant_id"`
			Environment     string    `json:"environment_ref"`
			Audience        string    `json:"audience"`
			Device          string    `json:"device_thumbprint"`
			AccessExpiresAt time.Time `json:"access_expires_at"`
		} `json:"data"`
	}
	d = json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&out) != nil || out.Code == nil || out.Message == "" {
		return Principal{}, PolicyDown
	}
	if out.Data == nil {
		// 对端码按已登记表比对，不在传输层自行编号或从文案猜码。
		if res.StatusCode == 401 && (*out.Code == int(Unauthorized) || *out.Code == int(CredentialExpired)) {
			return Principal{}, Unauthorized
		}
		if res.StatusCode == 403 && *out.Code == int(Forbidden) {
			return Principal{}, Forbidden
		}
		return Principal{}, PolicyDown
	}
	v := out.Data
	principal := Principal{p.tenant, p.environment, v.Employee, v.Device, p.lane}
	if res.StatusCode != 200 || *out.Code != 0 || out.Message != "success" || v.Audience != taskBFFAudience ||
		v.Tenant != p.tenant || v.Environment != p.environment || !id(v.Session) ||
		!v.AccessExpiresAt.After(time.Now()) || !principal.valid() {
		return Principal{}, PolicyDown
	}
	return principal, nil
}

func (p *PilotIdentity) RegisterTaskLoginOrigin(ctx context.Context, principal Principal, c Credentials, task string) error {
	if p == nil || p.client == nil || !id(task) || !principal.valid() || principal.Tenant != p.tenant ||
		principal.Environment != p.environment || principal.Lane != p.lane {
		return PolicyDown
	}
	if c.Audience != taskBFFAudience || !canonicalCoordinationValue(c.Bearer) ||
		len(c.Delegation) == 0 || len(c.Delegation) > 4096 {
		return Unauthorized
	}
	body, _ := json.Marshal(map[string]string{"audience": taskBFFAudience, "service_token": c.Bearer,
		"delegation": c.Delegation, "task_id": task, "tenant_id": p.tenant,
		"environment_ref": p.environment, "employee_id": principal.Employee})
	r, err := http.NewRequestWithContext(ctx, http.MethodPost,
		p.origin+"/internal/v1/identity/task-login-origins", bytes.NewReader(body))
	if err != nil {
		return PolicyDown
	}
	r.GetBody = nil
	r.Header.Set("Content-Type", "application/json")
	res, err := p.client.Do(r)
	if err != nil {
		return PolicyDown
	}
	defer res.Body.Close()
	return readTaskOriginResponse(res, task)
}

func readTaskOriginResponse(res *http.Response, task string) error {
	media, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil || media != "application/json" || res.Header.Get("Cache-Control") != "no-store" {
		return PolicyDown
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 4097))
	if err != nil || len(raw) > 4096 || !utf8.Valid(raw) {
		return PolicyDown
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if scan(decoder, 0) != nil {
		return PolicyDown
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil || len(obj) != 3 || fields(obj, "code", "message") != nil {
		return PolicyDown
	}
	var code Fault
	var message string
	if json.Unmarshal(obj["code"], &code) != nil || json.Unmarshal(obj["message"], &message) != nil || message == "" {
		return PolicyDown
	}
	if bytes.Equal(bytes.TrimSpace(obj["data"]), []byte("null")) {
		switch {
		case res.StatusCode == 401 && (code == Unauthorized || code == CredentialExpired):
			return code
		case res.StatusCode == 403 && code == Forbidden:
			return code
		}
	}
	var data map[string]string
	if res.StatusCode != 200 || code != 0 || message != "success" || json.Unmarshal(obj["data"], &data) != nil ||
		len(data) != 1 || data["task_id"] != task {
		return PolicyDown
	}
	return nil
}

const workerCoordinationPath = "/internal/v1/identity/worker-runtime-verifications"
const maxCoordinationResponse = 4096

// IdentityWorkerRuntime is the Governance client for online credential verification.
// It has no database access, task lookup, cached fallback, or credential exchange capability.
type IdentityWorkerRuntime struct {
	endpoint string
	client   *http.Client
}

// NewIdentityWorkerRuntime takes a deployment-owned Identity origin and a dedicated Governance certificate.
// A bare origin prevents configuration from silently changing the operation or placing secrets in a URL.
func NewIdentityWorkerRuntime(origin string, ca []byte, cert tls.Certificate) (*IdentityWorkerRuntime, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || origin != "https://"+u.Host ||
		len(cert.Certificate) == 0 || cert.PrivateKey == nil {
		return nil, Invalid
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return nil, Invalid
	}
	// Use configured roots only and never use the environment's HTTP proxy.
	// Following a redirect could disclose a bearer to a different endpoint.
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots,
			Certificates: []tls.Certificate{cert}},
		TLSHandshakeTimeout: 2 * time.Second, ResponseHeaderTimeout: 4 * time.Second,
		IdleConnTimeout: 30 * time.Second, DisableCompression: true,
	}
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return &IdentityWorkerRuntime{endpoint: origin + workerCoordinationPath, client: client}, nil
}

// ReadWorkerRuntime sends only workload authentication material to Identity.
// The caller must supply proof derived from a verified Worker TLS connection, not from a header.
// Use a fresh correlation ID for each live read, independent of the outer claim request ID.
func (p *IdentityWorkerRuntime) ReadWorkerRuntime(
	ctx context.Context, bearer, certificateProof string,
) (WorkerRuntimeFact, error) {
	if !canonicalCoordinationValue(bearer) || !canonicalCoordinationValue(certificateProof) {
		return WorkerRuntimeFact{}, Unauthorized
	}
	input := map[string]string{"worker_bearer": bearer, "certificate_thumbprint": certificateProof}
	data, err := p.workerVerification(ctx, input)
	if err != nil {
		return WorkerRuntimeFact{}, err
	}
	return parseCoordinationFact(data, certificateProof)
}

// AuthenticateWorkerExecutionRead receives proof and coordinates from the scoped
// Governance handlers, not from caller-supplied identity headers. Identity does
// not replace the subsequent current-claim check in those handlers.
func (p *IdentityWorkerRuntime) AuthenticateWorkerExecutionRead(ctx context.Context, c WorkerExecutionReadCredentials) (WorkerPrincipal, error) {
	if !canonicalCoordinationValue(c.Bearer) || !canonicalCoordinationValue(c.CertificateProof) ||
		(c.Audience != "taskRecovery" && c.Audience != "runtimeRead") ||
		!id(c.Task) || !id(c.Attempt) || !id(c.Claim) || c.Epoch < 1 || c.Epoch > maxEpoch {
		return WorkerPrincipal{}, Unauthorized
	}
	binding := executionReadBinding{c.Task, c.Attempt, c.Claim, c.Epoch}
	input := map[string]any{"read_bearer": c.Bearer, "reader_certificate_thumbprint": c.CertificateProof,
		"audience": c.Audience, "binding": binding}
	data, err := p.workerVerification(ctx, input)
	if err != nil {
		return WorkerPrincipal{}, err
	}
	return parseExecutionReadFact(data, c, binding)
}

type executionReadBinding struct {
	Task    string `json:"task_id"`
	Attempt string `json:"attempt_id"`
	Claim   string `json:"claim_id"`
	Epoch   int64  `json:"epoch"`
}

func parseExecutionReadFact(data json.RawMessage, c WorkerExecutionReadCredentials, binding executionReadBinding) (WorkerPrincipal, error) {
	var obj map[string]json.RawMessage
	if json.Unmarshal(data, &obj) != nil || len(obj) != 8 || fields(obj, "subject_kind", "audience", "binding",
		"reader_certificate_thumbprint", "tenant_id", "environment_ref", "lane_key", "worker_ref") != nil {
		return WorkerPrincipal{}, PolicyDown
	}
	var b map[string]json.RawMessage
	if json.Unmarshal(obj["binding"], &b) != nil || len(b) != 4 || fields(b, "task_id", "attempt_id", "claim_id", "epoch") != nil {
		return WorkerPrincipal{}, PolicyDown
	}
	var v struct {
		Subject     string               `json:"subject_kind"`
		Audience    string               `json:"audience"`
		Proof       string               `json:"reader_certificate_thumbprint"`
		Tenant      string               `json:"tenant_id"`
		Environment string               `json:"environment_ref"`
		Lane        string               `json:"lane_key"`
		Worker      string               `json:"worker_ref"`
		Binding     executionReadBinding `json:"binding"`
	}
	if json.Unmarshal(data, &v) != nil || v.Subject != "WORKER" || v.Audience != c.Audience ||
		v.Proof != c.CertificateProof || v.Binding != binding {
		return WorkerPrincipal{}, PolicyDown
	}
	principal := WorkerPrincipal{v.Tenant, v.Environment, v.Lane, v.Worker}
	if !principal.valid() {
		return WorkerPrincipal{}, PolicyDown
	}
	return principal, nil
}

func (p *IdentityWorkerRuntime) workerVerification(ctx context.Context, input any) (json.RawMessage, error) {
	if p == nil || p.client == nil {
		return nil, PolicyDown
	}
	rid, err := newID()
	if err != nil {
		return nil, PolicyDown
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return nil, PolicyDown
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, PolicyDown
	}
	// Disable replay of this credential-bearing body, even though the operation is read only.
	r.GetBody = nil
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Request-ID", rid)
	res, err := p.client.Do(r)
	if err != nil {
		return nil, PolicyDown
	}
	defer res.Body.Close()
	data, err := readWorkerVerificationResponse(res, rid)
	if ctx.Err() != nil {
		return nil, PolicyDown
	}
	return data, err
}

func canonicalCoordinationValue(s string) bool {
	if len(s) != 43 {
		return false
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(s)
	defer clear(raw)
	return err == nil && len(raw) == 32
}

func readWorkerVerificationResponse(res *http.Response, rid string) (json.RawMessage, error) {
	// Require exactly one matching correlation header before interpreting any identity decision.
	// An uncorrelated 401 cannot justify blaming or rotating the Worker's credential.
	ids := res.Header.Values("X-Request-ID")
	cache := res.Header.Values("Cache-Control")
	types := res.Header.Values("Content-Type")
	mt, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if len(ids) != 1 || ids[0] != rid || len(cache) != 1 || cache[0] != "no-store" ||
		len(types) != 1 || err != nil || mt != "application/json" {
		return nil, PolicyDown
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxCoordinationResponse+1))
	if err != nil || len(raw) > maxCoordinationResponse || !utf8.Valid(raw) {
		return nil, PolicyDown
	}
	// Reject duplicate keys and trailing data before interpreting the exact envelope fields.
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if scan(d, 0) != nil {
		return nil, PolicyDown
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil || len(obj) != 3 || fields(obj, "code", "message") != nil {
		return nil, PolicyDown
	}
	var code int
	var message string
	if json.Unmarshal(obj["code"], &code) != nil ||
		json.Unmarshal(obj["message"], &message) != nil || message == "" {
		return nil, PolicyDown
	}
	// Service authentication failures and other internal errors are not Worker denials.
	// Preserve only the two correlated, contract-valid credential rejections.
	if res.StatusCode == http.StatusUnauthorized && bytes.Equal(bytes.TrimSpace(obj["data"]), []byte("null")) {
		switch Fault(code) {
		case Unauthorized, CredentialExpired:
			return nil, Fault(code)
		}
	}
	if res.StatusCode != http.StatusOK || code != 0 || message != "success" {
		return nil, PolicyDown
	}
	return obj["data"], nil
}

func parseCoordinationFact(raw json.RawMessage, proof string) (WorkerRuntimeFact, error) {
	var v map[string]string
	if json.Unmarshal(raw, &v) != nil || len(v) != 7 {
		return WorkerRuntimeFact{}, PolicyDown
	}
	// Scope is projected from the authority; never substitute a default tenant or lane.
	p := WorkerPrincipal{v["tenant_id"], v["environment_ref"], v["lane_key"], v["worker_ref"]}
	if !p.valid() || v["subject_kind"] != "WORKER" || v["audience"] != workerRuntimeAudience ||
		v["certificate_thumbprint"] != proof {
		return WorkerRuntimeFact{}, PolicyDown
	}
	return WorkerRuntimeFact{Principal: p, Subject: v["subject_kind"], Audience: v["audience"],
		CertificateProof: proof, Active: true}, nil
}

var _ WorkerRuntimeAuthority = (*IdentityWorkerRuntime)(nil)
var _ WorkerExecutionReadAuthenticator = (*IdentityWorkerRuntime)(nil)
