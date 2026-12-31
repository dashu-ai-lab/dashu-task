package taskcoordinator

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHTTPSTariffs(t *testing.T) {
	now := time.Now().UTC()
	const schema = `{"scope":{"tenant_id":%q,"environment_ref":"env"},"unit":"credits","price_version":"v1",
"effective_at":%q,"ends_at":%q,"resources":[{"fence":{"resource_ref":{"id":"model","version_id":"model-v1",
"digest":"sha256:%s"},"binding_id":"b1","generation":1},"free":true}]}`
	response := func(tenant string, end time.Time) string {
		return fmt.Sprintf(schema, tenant, now.Add(-time.Hour).Format(time.RFC3339),
			end.Format(time.RFC3339), strings.Repeat("a", 64))
	}
	valid := response("tenant", now.Add(time.Hour))
	for _, tc := range []struct {
		name, body   string
		status       int
		allow, trust bool
	}{
		{"current", valid, 200, true, true},
		{"wrong scope", response("other", now.Add(time.Hour)), 200, false, true},
		{"expired", response("tenant", now.Add(-time.Minute)), 200, false, true},
		{"trailing JSON", valid + `{}`, 200, false, true},
		{"too large", valid + strings.Repeat(" ", tariffResponseLimit), 200, false, true},
		{"unavailable", valid, 503, false, true},
		{"redirect not followed", valid, 307, false, true},
		{"untrusted certificate", valid, 200, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/internal/v1/task-tariffs/current" || r.URL.Query().Get("tenant_id") != "tenant" ||
					r.URL.Query().Get("environment_ref") != "env" || r.Method != http.MethodGet {
					t.Error("unexpected tariff request")
				}
				w.Header().Set("Content-Type", "application/json")
				if tc.status == 307 {
					w.Header().Set("Location", "/must-not-follow")
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			roots := x509.NewCertPool()
			if tc.trust {
				roots.AddCert(server.Certificate())
			}
			client, err := NewHTTPSTariffs(server.URL, roots, server.TLS.Certificates[0])
			if err != nil {
				t.Fatal(err)
			}
			defer client.client.CloseIdleConnections()
			book, err := client.CurrentTariff(context.Background(), TariffScope{"tenant", "env"})
			if tc.allow {
				if err != nil || book.Version != "v1" || len(book.Resources) != 1 {
					t.Fatalf("invalid tariff: %v", err)
				}
			} else if !errors.Is(err, PolicyDown) || book.Version != "" {
				t.Fatalf("expected fail closed, got %v", err)
			}
		})
	}
}
