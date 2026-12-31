package taskcoordinator

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"os"
	"testing"
)

// TestExecutionBoundsPrivateWire 可连隔离二进制，确认同一配置在发布前后及撤销后的表现。
// 测试配置基于既有 fixture，不代表网关已证明生产模型的上限。
func TestExecutionBoundsPrivateWire(t *testing.T) {
	origin := os.Getenv("TASK_BOUNDS_WIRE_ORIGIN")
	if origin == "" {
		t.Skip("requires isolated execution-bounds-read fixture")
	}
	phase := os.Getenv("TASK_BOUNDS_WIRE_PHASE")
	switch phase {
	case "unpublished", "confirmed", "revoked":
	default:
		t.Fatal("invalid bounds wire phase")
	}
	client := newBoundsWireClient(t, origin)
	defer client.client.CloseIdleConnections()
	ctx := context.Background()
	in := testInput()
	var authority testAuthority
	facts, err := authority.Resolve(ctx, principal, resolution(in))
	if err != nil {
		t.Fatal(err)
	}
	key, err := ExecutionBoundsProfileKey(principal.Tenant, resolution(in), facts)
	if err != nil || key != legacyBoundsProfile {
		t.Fatalf("wire fixture profile changed: %s, %v", key, err)
	}
	got, err := client.TaskBounds(ctx, principal, in, facts)
	if phase == "confirmed" {
		if err != nil || len(got.Resources) != len(facts.Fences) || got.ValidUntil.IsZero() {
			t.Fatalf("expected complete confirmation: %v", err)
		}
		return
	}
	if !errors.Is(err, PolicyDown) || !got.ValidUntil.IsZero() {
		t.Fatalf("expected %s to fail closed: %v", phase, err)
	}
}

func newBoundsWireClient(t *testing.T, origin string) *HTTPSExecutionBounds {
	t.Helper()
	ca, err := os.ReadFile(os.Getenv("TASK_BOUNDS_WIRE_CA_FILE"))
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		t.Fatal("invalid fixture CA")
	}
	peer, err := tls.LoadX509KeyPair(os.Getenv("TASK_BOUNDS_WIRE_CERT_FILE"), os.Getenv("TASK_BOUNDS_WIRE_KEY_FILE"))
	if err != nil {
		t.Fatal(err)
	}
	client, err := NewHTTPSExecutionBounds(origin, roots, peer)
	if err != nil {
		t.Fatal(err)
	}
	return client
}
