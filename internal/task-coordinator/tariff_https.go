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

const tariffResponseLimit = 2 << 20

// HTTPSTariffs 从计量权威读取费率，任务进程不持有计量数据库凭据。
type HTTPSTariffs struct {
	endpoint url.URL
	client   *http.Client
}

// NewHTTPSTariffs 接受独立计量 HTTPS 地址、信任根和任务工作负载证书。
// 不跟随重定向、不经过环境代理，按地址校验服务端证书。
func NewHTTPSTariffs(origin string, roots *x509.CertPool, peer tls.Certificate) (*HTTPSTariffs, error) {
	u, client, err := newAuthorityHTTPS(origin, roots, peer)
	if err != nil {
		return nil, err
	}
	u.Path = "/internal/v1/task-tariffs/current"
	return &HTTPSTariffs{endpoint: u, client: client}, nil
}

// newAuthorityHTTPS 统一私有权威读的出站边界，防止凭据随重定向跨目标传递。
func newAuthorityHTTPS(
	origin string, roots *x509.CertPool, peer tls.Certificate,
) (url.URL, *http.Client, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.Opaque != "" || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		(u.Path != "" && u.Path != "/") || roots == nil || len(peer.Certificate) == 0 || peer.PrivateKey == nil {
		return url.URL{}, nil, Invalid
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{
		MinVersion: tls.VersionTLS12, RootCAs: roots.Clone(), Certificates: []tls.Certificate{peer},
	}, IdleConnTimeout: 30 * time.Second}
	client := &http.Client{Transport: transport, Timeout: 3 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return *u, client, nil
}

type tariffWire struct {
	Scope struct {
		Tenant      string `json:"tenant_id"`
		Environment string `json:"environment_ref"`
	} `json:"scope"`
	Unit        string           `json:"unit"`
	Version     string           `json:"price_version"`
	EffectiveAt time.Time        `json:"effective_at"`
	EndsAt      time.Time        `json:"ends_at"`
	Resources   []ResourceTariff `json:"resources"`
}

// CurrentTariff 拒绝任意非成功响应、错范围或失效费率，不用本地快照兜底。
func (s *HTTPSTariffs) CurrentTariff(ctx context.Context, scope TariffScope) (TariffVersion, error) {
	if s == nil || s.client == nil || !id(scope.Tenant) || !id(scope.Environment) {
		return TariffVersion{}, PolicyDown
	}
	u := s.endpoint
	u.RawQuery = url.Values{"tenant_id": {scope.Tenant}, "environment_ref": {scope.Environment}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return TariffVersion{}, PolicyDown
	}
	res, err := s.client.Do(req)
	if err != nil {
		return TariffVersion{}, PolicyDown
	}
	defer res.Body.Close()
	return decodeTariff(res, scope)
}

func decodeTariff(res *http.Response, scope TariffScope) (TariffVersion, error) {
	mediaType, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if res.StatusCode != http.StatusOK || err != nil || mediaType != "application/json" {
		return TariffVersion{}, PolicyDown
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, tariffResponseLimit+1))
	if err != nil || len(body) > tariffResponseLimit {
		return TariffVersion{}, PolicyDown
	}
	var wire tariffWire
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	if d.Decode(&wire) != nil || d.Decode(new(any)) != io.EOF {
		return TariffVersion{}, PolicyDown
	}
	book := TariffVersion{Scope: TariffScope{wire.Scope.Tenant, wire.Scope.Environment},
		Unit: wire.Unit, Version: wire.Version, EffectiveAt: wire.EffectiveAt,
		EndsAt: wire.EndsAt, Resources: wire.Resources}
	if !book.active(scope, time.Now()) || !validTariffVersion(book) {
		return TariffVersion{}, PolicyDown
	}
	return book, nil
}
