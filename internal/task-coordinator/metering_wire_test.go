package taskcoordinator

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"os"
	"testing"
)

// TestMeteringPrivateWire 仅对显式提供的隔离宿主运行，使用测试费率及账户。
func TestMeteringPrivateWire(t *testing.T) {
	origin := os.Getenv("TASK_METERING_WIRE_ORIGIN")
	if origin == "" {
		t.Skip("requires isolated metering-task-read fixture")
	}
	ca, err := os.ReadFile(os.Getenv("TASK_METERING_WIRE_CA_FILE"))
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		t.Fatal("invalid fixture CA")
	}
	peer, err := tls.LoadX509KeyPair(
		os.Getenv("TASK_METERING_WIRE_CERT_FILE"), os.Getenv("TASK_METERING_WIRE_KEY_FILE"),
	)
	if err != nil {
		t.Fatal(err)
	}
	tariffs, err := NewHTTPSTariffs(origin, roots, peer)
	if err != nil {
		t.Fatal(err)
	}
	defer tariffs.client.CloseIdleConnections()
	budget, err := NewHTTPSBudget(origin, roots, peer)
	if err != nil {
		t.Fatal(err)
	}
	defer budget.client.CloseIdleConnections()
	ctx := context.Background()
	for _, tc := range []struct {
		name, tenant, units, status string
	}{
		{"available", "wire-test", "5", "AVAILABLE"},
		{"insufficient", "wire-test", "11", "INSUFFICIENT"},
		{"wrong tenant", "other", "5", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			book, priceErr := tariffs.CurrentTariff(ctx, TariffScope{tc.tenant, "isolated"})
			p := Principal{Tenant: tc.tenant, Environment: "isolated", Employee: "employee",
				Device: "device", Lane: "main"}
			d := BudgetDemand{Unit: "credits", Groups: []string{}, Estimates: []EstimatedResource{{"model", tc.units}}}
			got, budgetErr := budget.CheckBudget(ctx, p, "", d)
			if tc.status == "" {
				if !errors.Is(priceErr, PolicyDown) || !errors.Is(budgetErr, PolicyDown) {
					t.Fatal("scope mismatch did not fail closed")
				}
			} else if priceErr != nil || budgetErr != nil || book.Version != "wire-price" || got.Status != tc.status {
				t.Fatalf("unexpected price version or budget status: %q, %q (%v, %v)",
					book.Version, got.Status, priceErr, budgetErr)
			}
		})
	}
}
