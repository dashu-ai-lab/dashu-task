package taskcoordinator

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type testLeaseAuthority struct {
	blocked, recoverable atomic.Bool
	boots                atomic.Int32
}

func (a *testLeaseAuthority) CheckClaim(context.Context, Principal, Input, Config) error {
	if a.blocked.Load() {
		return Forbidden
	}
	return nil
}
func (a *testLeaseAuthority) Bootstrap(_ context.Context, p Principal, b ExecutionBinding) (string, error) {
	if b.Device != p.Device || b.Epoch < 1 || b.Delegation != "" || !b.Config.valid() {
		return "", PolicyDown
	}
	a.boots.Add(1)
	return "intro-" + b.ID, nil
}
func (a *testLeaseAuthority) RecoveryProof(_ context.Context, p Principal, b ExecutionBinding) (string, error) {
	if b.Device != p.Device || !a.recoverable.Load() {
		return "", Conflict
	}
	return "safe-" + b.ID, nil
}

type leaseAuthenticator struct{}

func (leaseAuthenticator) Authenticate(_ context.Context, c Credentials) (Principal, error) {
	if c.Delegation != "test-delegation" {
		return Principal{}, Unauthorized
	}
	switch c.Audience {
	case "taskBff":
		if c.Bearer != "desktop-test" {
			return Principal{}, Unauthorized
		}
	case "taskRecovery":
		if c.Bearer != "recovery-test" {
			return Principal{}, Unauthorized
		}
	case "runtimeRead":
		if (c.RuntimePhase == "EXECUTE" && c.Bearer != "recovery-test") || (c.RuntimePhase == "CONFIRM" && c.Bearer != "coordinator-test") {
			return Principal{}, Unauthorized
		}
	default:
		return Principal{}, Unauthorized
	}
	return principal, nil
}
func waitAfter(t *testing.T, ctx context.Context, deadline time.Time) {
	t.Helper()
	timer := time.NewTimer(time.Until(deadline) + 5*time.Millisecond)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}
func TestPostgresLocalClaims(t *testing.T) {
	ctx, owner, db1, db2 := fixture(t, true)
	a := &testAuthority{}
	l := &testLeaseAuthority{}
	s, e := NewWithClaims(db1, a, 500*time.Millisecond, l, 2*time.Second)
	if e != nil {
		t.Fatal(e)
	}
	other, e := NewWithClaims(db2, a, 500*time.Millisecond, l, 2*time.Second)
	if e != nil {
		t.Fatal(e)
	}
	accept := func(key, mode string) (Task, Preview) {
		t.Helper()
		in := testInput()
		in.Mode = mode
		v, e := s.Preview(ctx, principal, in)
		if e != nil {
			t.Fatal(e)
		}
		r, e := s.Start(ctx, principal, key, Submit{in, v.Digest})
		if e != nil {
			t.Fatal(e)
		}
		task, e := s.GetTask(ctx, principal, r.Task)
		if e != nil {
			t.Fatal(e)
		}
		return task, v
	}
	count := func(table string, want int) {
		t.Helper()
		var n int
		if e := owner.QueryRowContext(ctx, "SELECT count(*) FROM task_runtime."+table).Scan(&n); e != nil || n != want {
			t.Fatalf("%s: %d want %d, %v", table, n, want, e)
		}
	}
	task, v := accept("local-task-create-001", "LOCAL")
	waitAfter(t, ctx, v.Expires) // accepted profile survives confirmation expiry
	_, e = s.ConfirmConfig(ctx, principal, task.Config)
	expectErr(t, e, Conflict)
	wrong := principal
	wrong.Device = "other-device"
	_, e = s.ClaimLocal(ctx, wrong, "wrong-device-claim1", task.ID, task.Attempt)
	expectErr(t, e, NotFound)
	_, e = s.ClaimLocal(ctx, principal, "wrong-attempt-claim1", task.ID, "wrong-attempt")
	expectErr(t, e, Conflict)
	a.stale.Store(true)
	_, e = s.ClaimLocal(ctx, principal, "stale-profile-claim1", task.ID, task.Attempt)
	expectErr(t, e, Conflict)
	a.stale.Store(false)
	type result struct {
		c Claim
		e error
	}
	ch := make(chan result, 2)
	key := "same-key-claim-0001"
	for _, svc := range []*Service{s, other} {
		go func(svc *Service) {
			c, e := svc.ClaimLocal(ctx, principal, key, task.ID, task.Attempt)
			ch <- result{c, e}
		}(svc)
	}
	x, y := <-ch, <-ch
	if x.e != nil || y.e != nil || x.c.ID != y.c.ID || !x.c.Expires.Equal(y.c.Expires) || x.c.Epoch != 1 || l.boots.Load() != 1 {
		t.Fatal(x, y, l.boots.Load())
	}
	c := x.c
	count("claims", 1)
	count("claim_commands", 1)
	count("claim_audit_outbox", 1)
	_, e = other.ClaimLocal(ctx, principal, "new-active-claim001", task.ID, task.Attempt)
	expectErr(t, e, Conflict)
	_, e = s.ClaimLocal(ctx, principal, key, task.ID, "another-attempt")
	expectErr(t, e, KeyConflict)
	b, e := other.ReadLocalBinding(ctx, principal, task.ID, task.Attempt, c.ID, c.Epoch)
	if e != nil || b.Config != task.Config || b.Device != principal.Device || b.Mode != "LOCAL" {
		t.Fatal(b, e)
	}
	cfg, e := s.ReadExecutionConfig(ctx, principal, task.Config, task.ID, task.Attempt, c.ID, c.Epoch)
	if e != nil || cfg.Ref != task.Config {
		t.Fatal(cfg, e)
	}
	_, e = s.ReadExecutionConfig(ctx, principal, ref("wrong-config"), task.ID, task.Attempt, c.ID, c.Epoch)
	expectErr(t, e, Conflict)
	_, e = s.ReadLocalBinding(ctx, principal, task.ID, task.Attempt, c.ID, 2)
	expectErr(t, e, Conflict)
	_, e = s.GetLocalClaim(ctx, wrong, task.ID, c.ID)
	expectErr(t, e, NotFound)
	wrong = principal
	wrong.Tenant = "other"
	_, e = s.GetLocalClaim(ctx, wrong, task.ID, c.ID)
	expectErr(t, e, NotFound)
	l.blocked.Store(true)
	_, e = s.ClaimLocal(ctx, principal, key, task.ID, task.Attempt)
	expectErr(t, e, Forbidden)
	_, e = s.GetLocalClaim(ctx, principal, task.ID, c.ID)
	expectErr(t, e, Forbidden)
	_, e = s.RenewLocal(ctx, principal, "revoked-renew-0001", task.ID, c.ID, c.Epoch)
	expectErr(t, e, Forbidden)
	l.blocked.Store(false)
	renewKey := "same-renew-key-0001"
	for _, svc := range []*Service{s, other} {
		go func(svc *Service) {
			r, e := svc.RenewLocal(ctx, principal, renewKey, task.ID, c.ID, c.Epoch)
			ch <- result{r, e}
		}(svc)
	}
	x, y = <-ch, <-ch
	if x.e != nil || y.e != nil || !x.c.Expires.Equal(y.c.Expires) || x.c.ID != c.ID || x.c.Delegation != c.Delegation || x.c.Expires.Before(c.Expires) || l.boots.Load() != 1 {
		t.Fatal(x, y)
	}
	renewed := x.c
	count("claims", 1)
	count("claim_commands", 2)
	count("claim_audit_outbox", 2)
	oldReceipt, e := s.ClaimLocal(ctx, principal, key, task.ID, task.Attempt)
	if e != nil || !oldReceipt.Expires.Equal(c.Expires) {
		t.Fatal(oldReceipt, e)
	}
	_, e = s.RenewLocal(ctx, principal, renewKey, task.ID, c.ID, 2)
	expectErr(t, e, KeyConflict)
	// Current state uses latest lease, not the original command response.
	actual, e := s.GetLocalClaim(ctx, principal, task.ID, c.ID)
	if e != nil || !actual.Expires.Equal(renewed.Expires) {
		t.Fatal(actual, e)
	}
	waitAfter(t, ctx, actual.Expires)
	if _, err := owner.ExecContext(ctx, `UPDATE task_runtime.claims SET expires_at=clock_timestamp()+interval '1 minute' WHERE id=$1`, c.ID); err == nil {
		t.Fatal("database permitted expired lease revival")
	}
	_, e = s.GetLocalClaim(ctx, principal, task.ID, c.ID)
	expectErr(t, e, Conflict)
	_, e = s.RenewLocal(ctx, principal, "expired-renew-0001", task.ID, c.ID, c.Epoch)
	expectErr(t, e, Conflict)
	_, e = s.ClaimLocal(ctx, principal, "recovery-claim-001", task.ID, task.Attempt)
	expectErr(t, e, Conflict)
	count("claims", 1)
	l.recoverable.Store(true)
	recovered, e := other.ClaimLocal(ctx, principal, "recovery-claim-001", task.ID, task.Attempt)
	if e != nil || recovered.Epoch != 2 || recovered.ID == c.ID || recovered.Delegation == c.Delegation {
		t.Fatal(recovered, e)
	}
	count("claims", 2)
	_, e = s.ReadLocalBinding(ctx, principal, task.ID, task.Attempt, c.ID, c.Epoch)
	expectErr(t, e, Conflict)
	_, e = s.RenewLocal(ctx, principal, "old-epoch-renew001", task.ID, c.ID, c.Epoch)
	expectErr(t, e, Conflict)
	// No implicit LOCAL -> BACKGROUND conversion or desktop claim of a background task.
	bg, _ := accept("background-create-01", "BACKGROUND")
	_, e = s.ClaimLocal(ctx, principal, "claim-bg-reject-001", bg.ID, bg.Attempt)
	expectErr(t, e, Conflict)
	count("claims", 2)
	// Concurrent distinct first keys produce only one current lease.
	second, _ := accept("second-local-create1", "LOCAL")
	for i, svc := range []*Service{s, other} {
		go func(i int, svc *Service) {
			c, e := svc.ClaimLocal(ctx, principal, fmt.Sprintf("competing-key-%04d", i), second.ID, second.Attempt)
			ch <- result{c, e}
		}(i, svc)
	}
	x, y = <-ch, <-ch
	if (x.e == nil) == (y.e == nil) {
		t.Fatal(x, y)
	}
	if x.e != nil {
		expectErr(t, x.e, Conflict)
	} else {
		expectErr(t, y.e, Conflict)
	}
	count("claims", 3)
	// Commit failure cannot leave a lease or its command/audit intent visible.
	third, _ := accept("third-local-create01", "LOCAL")
	if _, e = owner.ExecContext(ctx, `CREATE FUNCTION task_runtime.fail_claim_commit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'injected claim commit failure'; END $$; CREATE CONSTRAINT TRIGGER fail_claim_commit AFTER INSERT ON task_runtime.claim_audit_outbox DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION task_runtime.fail_claim_commit()`); e != nil {
		t.Fatal(e)
	}
	_, e = s.ClaimLocal(ctx, principal, "rollback-claim-0001", third.ID, third.Attempt)
	expectErr(t, e, Unknown)
	count("claims", 3)
	count("claim_commands", 4)
	count("claim_audit_outbox", 4)
	snap, e := s.GetTask(ctx, principal, third.ID)
	if e != nil || snap.Stage != "ACCEPTED" {
		t.Fatal(snap, e)
	}
	if _, e = owner.ExecContext(ctx, `DROP TRIGGER fail_claim_commit ON task_runtime.claim_audit_outbox`); e != nil {
		t.Fatal(e)
	}
	if _, e = other.ClaimLocal(ctx, principal, "rollback-claim-0001", third.ID, third.Attempt); e != nil {
		t.Fatal(e)
	}
	count("claims", 4)
	// Actual route response envelopes and separate identity/gateway recovery audience.
	fourth, _ := accept("fourth-local-create1", "LOCAL")
	mux := http.NewServeMux()
	if e = s.Mount(mux, leaseAuthenticator{}); e != nil {
		t.Fatal(e)
	}
	call := func(method, path, body, key, token string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("X-Task-Delegation", "test-delegation")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Idempotency-Key", key)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	base := "/internal/v1/tasks/" + fourth.ID
	w := call("POST", base+"/claims", encode(map[string]string{"attempt_id": fourth.Attempt}), "http-claim-key-0001", "desktop-test")
	var env struct {
		Data Claim `json:"data"`
	}
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &env) != nil || w.Header().Get("Location") != base+"/claims/"+env.Data.ID {
		t.Fatal(w.Code, w.Body.String(), w.Header())
	}
	location := w.Header().Get("Location")
	w = call("GET", location, "", "", "desktop-test")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call("POST", location+"/renewals", `{"epoch":1}`, "http-renew-key-0001", "desktop-test")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	bindingURL := base + "/attempts/" + fourth.Attempt + "/execution-binding?claim_id=" + env.Data.ID + "&epoch=1"
	w = call("GET", bindingURL, "", "", "desktop-test")
	if w.Code != 401 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call("GET", bindingURL, "", "", "recovery-test")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	configURL := "/internal/v1/runtime-configs/" + fourth.Config.ID + "/versions/" + fourth.Config.Version + "?digest=" + fourth.Config.Digest + "&phase=EXECUTE&task_id=" + fourth.ID + "&attempt_id=" + fourth.Attempt + "&claim_id=" + env.Data.ID + "&epoch=1"
	w = call("GET", configURL, "", "", "coordinator-test")
	if w.Code != 401 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call("GET", configURL, "", "", "recovery-test")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call("GET", configURL+"&epoch=2", "", "", "recovery-test")
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, e = db1.ExecContext(ctx, `UPDATE task_runtime.claims SET epoch=epoch+1`); e == nil {
		t.Fatal("lease role may not rewrite epoch")
	}
	var n int
	if e = db1.QueryRowContext(ctx, `SELECT count(*) FROM task_runtime.claims`).Scan(&n); e != nil || n != 0 {
		t.Fatal("RLS", n, e)
	}
}
