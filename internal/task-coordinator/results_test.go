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

type testResults struct{ unknown, denyArtifacts, wrongProof atomic.Bool }

func (a *testResults) VerifyResult(_ context.Context, p Principal, b ExecutionBinding, r Result) (ResultEvidence, error) {
	if b.Device != p.Device || b.Epoch != r.Epoch {
		return ResultEvidence{}, Forbidden
	}
	if a.unknown.Load() {
		return ResultEvidence{}, nil
	}
	v := ResultEvidence{true, "verified-" + b.ID, r.Outcome, r.Artifacts, r.Failure}
	if a.wrongProof.Load() {
		v.Outcome = "FAILED"
	}
	return v, nil
}
func (a *testResults) AuthorizeArtifacts(context.Context, Principal, []Ref) error {
	if a.denyArtifacts.Load() {
		return Forbidden
	}
	return nil
}
func TestCancellationRequiresExecutionAuthority(t *testing.T) {
	for _, tc := range []struct {
		name, kind, mode, state, want string
	}{
		{"workflow_without_claim", "WORKFLOW", "", "QUEUED", "RECONCILING"},
		{"workflow_with_background_hint", "WORKFLOW", "BACKGROUND", "QUEUED", "RECONCILING"},
		{"unsupported_mode", "OPEN_TASK", "UNKNOWN", "QUEUED", "RECONCILING"},
		{"in_doubt_local", "OPEN_TASK", "LOCAL", "RECONCILING", "RECONCILING"},
		{"active_worker", "OPEN_TASK", "BACKGROUND", "RUNNING", "CANCEL_REQUESTED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 不传事务，证明这些分支不读取 Harness 领取历史来确认取消。
			v := lockedTask{status: tc.state, input: Input{Kind: tc.kind, Mode: tc.mode}}
			status, stage, op, err := cancellationState(context.Background(), nil, Principal{}, v)
			if err != nil || status != tc.want || stage != "CANCEL_REQUESTED" || op != "RECONCILING" {
				t.Fatalf("status=%s stage=%s operation=%s error=%v", status, stage, op, err)
			}
		})
	}
}

func TestResultFailureCodeMatchesContract(t *testing.T) {
	for _, tc := range []struct {
		name, outcome string
		code          int64
		withCode      bool
		want          bool
	}{
		{"failed_valid", "FAILED", 500001, true, true},
		{"failed_missing", "FAILED", 0, false, false},
		{"failed_zero", "FAILED", 0, true, false},
		{"failed_short", "FAILED", 99999, true, false},
		{"failed_long", "FAILED", 1000000, true, false},
		{"success_no_code", "SUCCEEDED", 0, false, true},
		{"success_with_code", "SUCCEEDED", 500001, true, false},
		{"cancel_with_code", "CANCELLED", 500001, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := Result{Epoch: 1, Outcome: tc.outcome, Artifacts: []Ref{}}
			if tc.withCode {
				r.Failure = &tc.code
			}
			if got := validResult(r); got != tc.want {
				t.Fatalf("validResult=%v, want %v", got, tc.want)
			}
		})
	}
}

func TestPostgresTaskResults(t *testing.T) {
	ctx, owner, db1, db2 := baselineFixture(t,
		"grants/grant_task_runtime.sql", "grants/grant_task_results.sql", "grants/grant_task_list_cursors.sql")
	a := &testAuthority{}
	l := &testLeaseAuthority{}
	proof := &testResults{}
	s, e := NewWithResults(db1, a, time.Minute, l, time.Minute, proof)
	if e != nil {
		t.Fatal(e)
	}
	other, _ := NewWithResults(db2, a, time.Minute, l, time.Minute, proof)
	accept := func(key, mode string) Task {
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
		return task
	}
	claim := func(v Task, key string) Claim {
		t.Helper()
		c, e := s.ClaimLocal(ctx, principal, key, v.ID, v.Attempt)
		if e != nil {
			t.Fatal(e)
		}
		return c
	}
	op := func(v Task, status string) {
		t.Helper()
		o, e := other.GetOperation(ctx, principal, v.Operation)
		if e != nil || o.Status != status {
			t.Fatal(o, e)
		}
	}
	count := func(table string, want int) {
		t.Helper()
		var n int
		if e := owner.QueryRowContext(ctx, "SELECT count(*) FROM task_runtime."+table).Scan(&n); e != nil || n != want {
			t.Fatalf("%s %d want %d %v", table, n, want, e)
		}
	}
	// A queued task with no lawful claim can be cancelled atomically.
	queued := accept("queued-create-0001", "BACKGROUND")
	v, e := s.Cancel(ctx, principal, "queued-cancel-0001", queued.ID, "用户取消")
	if e != nil || v.Status != "CANCELLED" || v.Sequence != 1 {
		t.Fatal(v, e)
	}
	op(v, "CANCELLED")
	_, e = s.ClaimLocal(ctx, principal, "cancelled-claim-001", queued.ID, queued.Attempt)
	expectErr(t, e, Conflict)
	task := accept("results-create-0001", "LOCAL")
	c := claim(task, "results-claim-0001")
	event := ClaimEvent{"started", c.Epoch, 1, "STARTED", "开始处理"}
	wrong := principal
	wrong.Device = "wrong-device"
	_, e = s.RecordEvent(ctx, wrong, "wrong-event-key001", task.ID, c.ID, event)
	expectErr(t, e, NotFound)
	bad := event
	bad.Epoch++
	_, e = s.RecordEvent(ctx, principal, "old-epoch-event001", task.ID, c.ID, bad)
	expectErr(t, e, Conflict)
	bad = event
	bad.Sequence = 2
	_, e = s.RecordEvent(ctx, principal, "gap-event-key-0001", task.ID, c.ID, bad)
	expectErr(t, e, Conflict)
	type response struct {
		v Task
		e error
	}
	ch := make(chan response, 2)
	for _, svc := range []*Service{s, other} {
		go func(svc *Service) {
			v, e := svc.RecordEvent(ctx, principal, "same-event-key-001", task.ID, c.ID, event)
			ch <- response{v, e}
		}(svc)
	}
	x, y := <-ch, <-ch
	if x.e != nil || y.e != nil || x.v.Sequence != 1 || y.v.Sequence != 1 || x.v.Status != "RUNNING" {
		t.Fatal(x, y)
	}
	op(task, "RUNNING")
	dup, e := s.RecordEvent(ctx, principal, "other-event-key001", task.ID, c.ID, event)
	if e != nil || dup.Sequence != 1 {
		t.Fatal(dup, e)
	}
	bad = event
	bad.Summary = "changed"
	_, e = s.RecordEvent(ctx, principal, "other-event-key002", task.ID, c.ID, bad)
	expectErr(t, e, KeyConflict)
	event2 := ClaimEvent{"progress", c.Epoch, 2, "PROGRESS", "处理中"}
	v, e = s.RecordEvent(ctx, principal, "progress-key-0001", task.ID, c.ID, event2)
	if e != nil || v.Sequence != 2 {
		t.Fatal(v, e)
	}
	page, e := s.ListEvents(ctx, principal, task.ID, nil, "", 1)
	if e != nil || page.Next == nil || len(page.Items) != 1 || page.Items[0].Sequence != 1 {
		t.Fatal(page, e)
	}
	v, e = s.Cancel(ctx, principal, "active-cancel-0001", task.ID, "停止任务")
	if e != nil || v.Status != "CANCEL_REQUESTED" || v.Sequence != 3 {
		t.Fatal(v, e)
	}
	op(v, "RECONCILING")
	_, e = s.ReadLocalBinding(ctx, principal, task.ID, task.Attempt, c.ID, c.Epoch)
	expectErr(t, e, Conflict)
	_, e = s.RenewLocal(ctx, principal, "cancel-renew-00001", task.ID, c.ID, c.Epoch)
	expectErr(t, e, Conflict)
	event3 := ClaimEvent{"late", c.Epoch, 3, "PROGRESS", "不应写入"}
	_, e = s.RecordEvent(ctx, principal, "late-event-key0001", task.ID, c.ID, event3)
	expectErr(t, e, Conflict)
	page2, e := other.ListEvents(ctx, principal, task.ID, nil, *page.Next, 50)
	if e != nil || page2.Next != nil || len(page2.Items) != 1 || page2.Items[0].Sequence != 2 {
		t.Fatal(page2, e)
	}
	_, e = s.ListEvents(ctx, principal, queued.ID, nil, *page.Next, 50)
	expectErr(t, e, Conflict)
	lower := int64(2)
	page3, e := s.ListEvents(ctx, principal, task.ID, &lower, "", 50)
	if e != nil || len(page3.Items) != 1 || page3.Items[0].Type != "CANCEL_REQUESTED" {
		t.Fatal(page3, e)
	}
	// Trusted terminal proof after cancellation may still reveal actual success.
	result := Result{Epoch: c.Epoch, Outcome: "SUCCEEDED", Artifacts: []Ref{ref("artifact")}}
	proof.wrongProof.Store(true)
	_, e = s.Complete(ctx, principal, "result-proof-key001", task.ID, c.ID, result)
	expectErr(t, e, PolicyDown)
	proof.wrongProof.Store(false)
	proof.denyArtifacts.Store(true)
	_, e = s.Complete(ctx, principal, "result-proof-key001", task.ID, c.ID, result)
	expectErr(t, e, Forbidden)
	proof.denyArtifacts.Store(false)
	for _, svc := range []*Service{s, other} {
		go func(svc *Service) {
			v, e := svc.Complete(ctx, principal, "result-proof-key001", task.ID, c.ID, result)
			ch <- response{v, e}
		}(svc)
	}
	x, y = <-ch, <-ch
	if x.e != nil || y.e != nil || x.v.Status != "SUCCEEDED" || x.v.Sequence != 4 || digest(x.v) != digest(y.v) {
		t.Fatal(x, y)
	}
	op(x.v, "SUCCEEDED")
	count("results", 1)
	v, e = other.GetTask(ctx, principal, task.ID)
	if e != nil || len(v.Artifacts) != 1 || v.Artifacts[0] != result.Artifacts[0] {
		t.Fatal(v, e)
	}
	proof.denyArtifacts.Store(true)
	_, e = s.GetTask(ctx, principal, task.ID)
	expectErr(t, e, Forbidden)
	_, e = s.Complete(ctx, principal, "result-proof-key001", task.ID, c.ID, result)
	expectErr(t, e, Forbidden)
	proof.denyArtifacts.Store(false)
	_, e = s.RecordEvent(ctx, principal, "post-terminal-0001", task.ID, c.ID, event3)
	expectErr(t, e, Conflict)
	// Unknown evidence cannot create terminal facts or release the original claim.
	unknown := accept("unknown-create-0001", "LOCAL")
	uc := claim(unknown, "unknown-claim-0001")
	proof.unknown.Store(true)
	v, e = s.Complete(ctx, principal, "unknown-result-001", unknown.ID, uc.ID, Result{Epoch: uc.Epoch, Outcome: "FAILED", Artifacts: []Ref{}, Failure: func() *int64 { v := int64(500001); return &v }()})
	if e != nil || v.Status != "RECONCILING" || len(v.Artifacts) != 0 {
		t.Fatal(v, e)
	}
	op(v, "RECONCILING")
	var reported, persisted string
	if e = owner.QueryRowContext(ctx, `SELECT reported_result->>'outcome',outcome FROM task_runtime.results WHERE claim_id=$1`, uc.ID).Scan(&reported, &persisted); e != nil || reported != "FAILED" || persisted != "RECONCILING" {
		t.Fatal(reported, persisted, e)
	}
	proof.unknown.Store(false)
	_, e = s.ClaimLocal(ctx, principal, "unknown-reclaim001", unknown.ID, unknown.Attempt)
	expectErr(t, e, Conflict)
	var retired bool
	if e = owner.QueryRowContext(ctx, `SELECT retired_at IS NOT NULL FROM task_runtime.claims WHERE id=$1`, uc.ID).Scan(&retired); e != nil || retired {
		t.Fatal(retired, e)
	}
	// Deferred failure rolls back events, state, results and receipt together.
	rollback := accept("rollback-result-create", "LOCAL")
	rc := claim(rollback, "rollback-result-claim")
	if _, e = owner.ExecContext(ctx, `CREATE FUNCTION task_runtime.fail_state_commit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'injected state commit failure'; END $$; CREATE CONSTRAINT TRIGGER fail_state_commit AFTER INSERT ON task_runtime.state_audit_outbox DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION task_runtime.fail_state_commit()`); e != nil {
		t.Fatal(e)
	}
	rr := Result{Epoch: rc.Epoch, Outcome: "CANCELLED", Artifacts: []Ref{}}
	_, e = s.Complete(ctx, principal, "rollback-result-key1", rollback.ID, rc.ID, rr)
	expectErr(t, e, Unknown)
	count("results", 2)
	v, e = s.GetTask(ctx, principal, rollback.ID)
	if e != nil || v.Status != "QUEUED" || v.Sequence != 0 {
		t.Fatal(v, e)
	}
	if _, e = owner.ExecContext(ctx, `DROP TRIGGER fail_state_commit ON task_runtime.state_audit_outbox`); e != nil {
		t.Fatal(e)
	}
	v, e = other.Complete(ctx, principal, "rollback-result-key1", rollback.ID, rc.ID, rr)
	if e != nil || v.Status != "CANCELLED" {
		t.Fatal(v, e)
	}
	// Cancel versus initial claim: no outcome permits a new lease on a cancelled task.
	race := accept("race-cancel-create1", "LOCAL")
	claims := make(chan error, 1)
	go func() {
		_, e := other.ClaimLocal(ctx, principal, "race-claim-key-0001", race.ID, race.Attempt)
		claims <- e
	}()
	v, e = s.Cancel(ctx, principal, "race-cancel-key-001", race.ID, "race")
	ce := <-claims
	if e != nil {
		t.Fatal(e)
	}
	if v.Status == "CANCELLED" {
		expectErr(t, ce, Conflict)
	} else if v.Status != "CANCEL_REQUESTED" || ce != nil {
		t.Fatal(v, ce)
	}
	// Terminal failure uses the independently verified registered code (HTTP read stays 200).
	failed := accept("verified-fail-create", "LOCAL")
	fc := claim(failed, "verified-fail-claim1")
	failureCode := int64(500001)
	v, e = s.Complete(ctx, principal, "verified-fail-key001", failed.ID, fc.ID, Result{Epoch: fc.Epoch, Outcome: "FAILED", Artifacts: []Ref{}, Failure: &failureCode})
	if e != nil || v.Status != "FAILED" {
		t.Fatal(v, e)
	}
	fo, e := other.GetOperation(ctx, principal, failed.Operation)
	if e != nil || fo.Status != "FAILED" || fo.Failure == nil || *fo.Failure != failureCode {
		t.Fatal(fo, e)
	}
	if _, e = owner.ExecContext(ctx, `UPDATE task_runtime.tasks SET status='RUNNING',snapshot_sequence=snapshot_sequence+1 WHERE id=$1`, failed.ID); e == nil {
		t.Fatal("terminal task revived")
	}
	if _, e = owner.ExecContext(ctx, `UPDATE task_runtime.operations SET status='RUNNING',failure_code=NULL WHERE id=$1`, failed.Operation); e == nil {
		t.Fatal("terminal operation revived")
	}
	pending := accept("snapshot-guard-create", "LOCAL")
	if _, e = owner.ExecContext(ctx, `UPDATE task_runtime.tasks SET snapshot_sequence=snapshot_sequence+1 WHERE id=$1`, pending.ID); e == nil {
		t.Fatal("snapshot committed without event")
	}
	// Exercise four existing HTTP routes, including stable event watermarks.
	ht := accept("http-results-create1", "LOCAL")
	hc := claim(ht, "http-results-claim01")
	mux := http.NewServeMux()
	if e = s.Mount(mux, leaseAuthenticator{}); e != nil {
		t.Fatal(e)
	}
	call := func(method, path, body, key string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer desktop-test")
		r.Header.Set("X-Task-Delegation", "test-delegation")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Idempotency-Key", key)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	base := "/internal/v1/tasks/" + ht.ID
	cp := base + "/claims/" + hc.ID
	w := call("POST", cp+"/events", encode(map[string]any{"event": ClaimEvent{"start", hc.Epoch, 1, "STARTED", "start"}}), "http-event-key-0001")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call("POST", base+"/cancellations", `{"reason":"cancel"}`, "http-cancel-key001")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call("POST", cp+"/results", encode(Result{Epoch: hc.Epoch, Outcome: "CANCELLED", Artifacts: []Ref{}}), "http-result-key001")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call("GET", base+"/events?limit=1", "", "")
	var envelope struct {
		Data EventPage `json:"data"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &envelope) != nil || envelope.Data.Next == nil {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call("GET", fmt.Sprintf("%s/events?cursor=%s&after_sequence=1", base, *envelope.Data.Next), "", "")
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
}
