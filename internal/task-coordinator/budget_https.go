package taskcoordinator

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"math/big"
	"mime"
	"net/http"
	"net/url"
	"strings"
)

// HTTPSBudget 实现任务预检的预算读取；不向任务进程授予账本访问权。
type HTTPSBudget struct {
	endpoint url.URL
	client   *http.Client
}

// NewHTTPSBudget 与费率客户端共用 HTTPS、证书校验和超时策略。
func NewHTTPSBudget(origin string, roots *x509.CertPool, peer tls.Certificate) (*HTTPSBudget, error) {
	u, client, err := newAuthorityHTTPS(origin, roots, peer)
	if err != nil {
		return nil, err
	}
	u.Path = "/internal/v1/task-budget-checks"
	return &HTTPSBudget{endpoint: u, client: client}, nil
}

// budgetCheckWire 只发送已核实身份、归属与资源估算，不含任务正文和材料。
type budgetCheckWire struct {
	Tenant      string              `json:"tenant_id"`
	Environment string              `json:"environment_ref"`
	Employee    string              `json:"employee_id"`
	Project     string              `json:"project_id,omitempty"`
	Unit        string              `json:"unit"`
	Groups      []string            `json:"groups"`
	Estimates   []EstimatedResource `json:"estimates"`
}

// CheckBudget 不把依赖不可用转成 UNKNOWN；后者必须来自计量的有效业务响应。
func (s *HTTPSBudget) CheckBudget(ctx context.Context, p Principal, project string, d BudgetDemand) (Budget, error) {
	if s == nil || s.client == nil || !p.valid() || (project != "" && !id(project)) ||
		!id(d.Unit) || len(d.Unit) > 32 || d.Groups == nil || len(d.Groups) > 100 {
		return Budget{}, PolicyDown
	}
	units, ok := budgetTotal(d.Estimates)
	if !ok {
		return Budget{}, PolicyDown
	}
	q := budgetCheckWire{p.Tenant, p.Environment, p.Employee, project, d.Unit, d.Groups, d.Estimates}
	body, err := json.Marshal(q)
	if err != nil {
		return Budget{}, PolicyDown
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return Budget{}, PolicyDown
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := s.client.Do(req)
	if err != nil {
		return Budget{}, PolicyDown
	}
	defer res.Body.Close()
	status, ok := decodeBudgetStatus(res)
	if !ok {
		return Budget{}, PolicyDown
	}
	return Budget{Status: status, Unit: d.Unit, Units: units}, nil
}

// budgetTotal 保持估算的十进制精度，不用浮点，也不采用远端给出的估算数。
func budgetTotal(estimates []EstimatedResource) (string, bool) {
	if len(estimates) == 0 || len(estimates) > 201 {
		return "", false
	}
	seen := make(map[string]bool, len(estimates))
	total := new(big.Rat)
	for _, e := range estimates {
		if !id(e.Resource) || seen[e.Resource] || !quoteUnits.MatchString(e.Units) {
			return "", false
		}
		v, ok := new(big.Rat).SetString(e.Units)
		if !ok || v.Sign() <= 0 {
			return "", false
		}
		seen[e.Resource] = true
		total.Add(total, v)
	}
	return strings.TrimRight(strings.TrimRight(total.FloatString(8), "0"), "."), true
}

func decodeBudgetStatus(res *http.Response) (string, bool) {
	const bodyLimit = 1024
	media, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if res.StatusCode != http.StatusOK || err != nil || media != "application/json" {
		return "", false
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, bodyLimit+1))
	if err != nil || len(body) > bodyLimit {
		return "", false
	}
	var wire struct {
		Status string `json:"status"`
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	if d.Decode(&wire) != nil || d.Decode(new(any)) != io.EOF {
		return "", false
	}
	switch wire.Status {
	case "AVAILABLE", "INSUFFICIENT", "UNKNOWN":
		return wire.Status, true
	default:
		return "", false
	}
}
