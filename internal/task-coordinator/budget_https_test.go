package taskcoordinator

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHTTPSBudget(t *testing.T) {
	for _, tc := range []struct {
		name, body, status string
		code               int
	}{
		{"available", `{"status":"AVAILABLE"}`, "AVAILABLE", 200},
		{"insufficient", `{"status":"INSUFFICIENT"}`, "INSUFFICIENT", 200},
		{"unknown", `{"status":"UNKNOWN"}`, "UNKNOWN", 200},
		{"unexpected status", `{"status":"OK"}`, "", 200},
		{"unexpected data", `{"status":"AVAILABLE","balance":"100"}`, "", 200},
		{"outage", `{"status":"UNKNOWN"}`, "", 503},
		{"redirect", `{"status":"AVAILABLE"}`, "", 307},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var q budgetCheckWire
				if r.Method != "POST" || r.URL.Path != "/internal/v1/task-budget-checks" ||
					json.NewDecoder(r.Body).Decode(&q) != nil || q.Groups == nil || q.Project != "p1" ||
					q.Tenant != "t1" || q.Environment != "env" || q.Employee != "e1" || len(q.Estimates) != 2 {
					t.Error("unexpected request")
				}
				w.Header().Set("Content-Type", "application/json")
				if tc.code == 307 {
					w.Header().Set("Location", "/must-not-follow")
				}
				w.WriteHeader(tc.code)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			roots := x509.NewCertPool()
			roots.AddCert(server.Certificate())
			client, err := NewHTTPSBudget(server.URL, roots, server.TLS.Certificates[0])
			if err != nil {
				t.Fatal(err)
			}
			defer client.client.CloseIdleConnections()
			p := Principal{Tenant: "t1", Environment: "env", Employee: "e1", Device: "d1", Lane: "lane"}
			d := BudgetDemand{Unit: "cu", Groups: []string{},
				Estimates: []EstimatedResource{{"m1", "0.1"}, {"m2", "0.2"}}}
			got, err := client.CheckBudget(context.Background(), p, "p1", d)
			if tc.status == "" {
				if !errors.Is(err, PolicyDown) || got != (Budget{}) {
					t.Fatalf("expected fail closed: %v, %v", got, err)
				}
			} else if err != nil || got != (Budget{Status: tc.status, Unit: "cu", Units: "0.3"}) {
				t.Fatalf("unexpected budget: %v, %v", got, err)
			}
		})
	}
}
