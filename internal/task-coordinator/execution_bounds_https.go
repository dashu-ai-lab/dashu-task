package taskcoordinator

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"time"
)

// HTTPSExecutionBounds 实现任务预检的执行能力读端口，不持有运行权威数据库凭据。
type HTTPSExecutionBounds struct {
	endpoint url.URL
	client   *http.Client
}

// NewHTTPSExecutionBounds 只连接显式配置的私有权威地址，不接受重定向。
func NewHTTPSExecutionBounds(origin string, roots *x509.CertPool, peer tls.Certificate) (*HTTPSExecutionBounds, error) {
	u, c, err := newAuthorityHTTPS(origin, roots, peer)
	if err != nil {
		return nil, err
	}
	u.Path = "/internal/v1/execution-bounds/current"
	return &HTTPSExecutionBounds{endpoint: u, client: c}, nil
}

type boundsWireKey struct {
	Tenant      string `json:"tenant_id"`
	Environment string `json:"environment_ref"`
	Lane        string `json:"lane_key"`
	Profile     string `json:"profile_digest"`
}

// TaskBounds 只发送完整作用域和本地计算的摘要，不把正文或用户信息交给网关读取端。
func (s *HTTPSExecutionBounds) TaskBounds(
	ctx context.Context, p Principal, in Input, facts ConfigFacts,
) (ExecutionBounds, error) {
	if s == nil || s.client == nil || !p.valid() || facts.Environment != p.Environment || facts.Lane != p.Lane {
		return ExecutionBounds{}, PolicyDown
	}
	profile, err := ExecutionBoundsProfileKey(p.Tenant, resolution(in), facts)
	if err != nil {
		return ExecutionBounds{}, PolicyDown
	}
	key := boundsWireKey{p.Tenant, p.Environment, p.Lane, profile}
	u := s.endpoint
	u.RawQuery = url.Values{"tenant_id": {key.Tenant}, "environment_ref": {key.Environment},
		"lane_key": {key.Lane}, "profile_digest": {key.Profile}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return ExecutionBounds{}, PolicyDown
	}
	res, err := s.client.Do(req)
	if err != nil {
		return ExecutionBounds{}, PolicyDown
	}
	defer res.Body.Close()
	return decodeCurrentBounds(res, key, facts)
}

// decodeCurrentBounds 不接受过期、错配置、缺少资源或额外工具的确认。
// 执行上限会用于任务估算，并不替代网关在实际发送时进行的检查。
func decodeCurrentBounds(res *http.Response, key boundsWireKey, facts ConfigFacts) (ExecutionBounds, error) {
	const limit = 257 << 10
	media, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if res.StatusCode != http.StatusOK || err != nil || media != "application/json" {
		return ExecutionBounds{}, PolicyDown
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(body) > limit {
		return ExecutionBounds{}, PolicyDown
	}
	var wire struct {
		Key        boundsWireKey    `json:"key"`
		ValidUntil time.Time        `json:"valid_until"`
		Resources  []ResourceBounds `json:"resources"`
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	if d.Decode(&wire) != nil || d.Decode(new(any)) != io.EOF || wire.Key != key ||
		!time.Now().Before(wire.ValidUntil) || !exactBounds(facts, wire.Resources) {
		return ExecutionBounds{}, PolicyDown
	}
	return ExecutionBounds{ValidUntil: wire.ValidUntil, Resources: wire.Resources}, nil
}
