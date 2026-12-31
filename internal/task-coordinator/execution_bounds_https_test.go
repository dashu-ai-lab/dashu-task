package taskcoordinator

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// 该值由旧 Governance 代码在同一输入下独立生成，不从本实现动态计算预期值。
const legacyBoundsProfile = "sha256:dbaec83201655706c6ac450bdde9cd2687558521f5df2f5848b1bc5ce5609395"

func TestHTTPSTaskBounds(t *testing.T) {
	var authority testAuthority
	in := testInput()
	facts, err := authority.Resolve(context.Background(), principal, resolution(in))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name        string
		wrong, late bool
		missing     bool
		status      int
	}{
		{"legacy digest compatible", false, false, false, 200},
		{"wrong profile", true, false, false, 200},
		{"expired", false, true, false, 200},
		{"incomplete fences", false, false, true, 200},
		{"revoked or unavailable", false, false, false, 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				if r.Method != "GET" || r.URL.Path != "/internal/v1/execution-bounds/current" || len(q) != 4 ||
					q.Get("tenant_id") != principal.Tenant || q.Get("environment_ref") != principal.Environment ||
					q.Get("lane_key") != principal.Lane || q.Get("profile_digest") != legacyBoundsProfile {
					t.Error("incompatible execution bounds query")
				}
				key := boundsWireKey{principal.Tenant, principal.Environment, principal.Lane, legacyBoundsProfile}
				until := time.Now().Add(time.Minute)
				caps := fixtureBoundsResources(facts)
				if tc.wrong {
					key.Profile = "other"
				}
				if tc.late {
					until = until.Add(-2 * time.Minute)
				}
				if tc.missing {
					caps = nil
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_ = json.NewEncoder(w).Encode(map[string]any{"key": key, "valid_until": until, "resources": caps})
			}))
			defer server.Close()
			roots := x509.NewCertPool()
			roots.AddCert(server.Certificate())
			client, err := NewHTTPSExecutionBounds(server.URL, roots, server.TLS.Certificates[0])
			if err != nil {
				t.Fatal(err)
			}
			defer client.client.CloseIdleConnections()
			result, err := client.TaskBounds(context.Background(), principal, in, facts)
			if tc.wrong || tc.late || tc.missing || tc.status != 200 {
				if !errors.Is(err, PolicyDown) || !result.ValidUntil.IsZero() {
					t.Fatalf("expected fail closed: %v", err)
				}
			} else if err != nil || len(result.Resources) != len(facts.Fences) {
				t.Fatalf("expected complete bounds: %v", err)
			}
		})
	}
}

func fixtureBoundsResources(facts ConfigFacts) []ResourceBounds {
	caps := make([]ResourceBounds, 0, len(facts.Fences))
	for _, f := range facts.Fences {
		r := ResourceBounds{Fence: f}
		if f.Resource == facts.Model {
			r.MaxCalls, r.MaxInputTokensPerCall, r.MaxOutputTokensPerCall = 3, 20, 32
		}
		for _, selection := range facts.Resources {
			if selection.Resource == f.Resource && selection.Kind == "MCP" {
				r.ToolCalls = map[string]int64{}
				for _, tool := range selection.Tools {
					r.ToolCalls[tool] = 1
				}
			}
		}
		caps = append(caps, r)
	}
	return caps
}
