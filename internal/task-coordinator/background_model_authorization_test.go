package taskcoordinator

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func applyModelSchema(t *testing.T, ctx context.Context, owner, reader *sql.DB, files ...string) {
	t.Helper()
	var role string
	if err := reader.QueryRowContext(ctx, `SELECT current_user`).Scan(&role); err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		raw, err := os.ReadFile("../../schema/" + file)
		if err != nil {
			t.Fatal(err)
		}
		q := strings.ReplaceAll(string(raw), `:"dispatch_read_role"`, pgx.Identifier{role}.Sanitize())
		q = strings.ReplaceAll(q, `:"runtime_role"`, pgx.Identifier{role}.Sanitize())
		dispatchFixtureExec(t, ctx, owner, q)
	}
}

func modelRequest(w WorkerPrincipal, task WorkerTaskScope) RuntimeAuthorizationInput {
	return RuntimeAuthorizationInput{
		Tenant: w.Tenant, Environment: w.Environment, Lane: w.Lane, Worker: w.Worker,
		Proof: "holder-proof", Employee: task.Owner.Employee, Project: project(task.Input.Project),
		Task: task.TaskID, Attempt: task.AttemptID, Claim: "claim", Epoch: 1, Config: task.Config.Ref,
		Kind: "MODEL_GATEWAY", Resources: []string{}, Audience: "model", Credential: "credential",
		Delegation: "runtime-delegation", ExpectedPolicy: "revision-a",
	}
}

func seedTaskAction(t *testing.T, ctx context.Context, db *sql.DB, w WorkerPrincipal, task WorkerTaskScope,
	action string,
) {
	t.Helper()
	const actionSQL = `INSERT INTO task_runtime.background_worker_actions
 VALUES($1,$2,$3,$4,$5,now()-interval '1 minute',now()+interval '5 minutes',NULL)`
	dispatchFixtureExec(t, ctx, db, actionSQL, w.Tenant, w.Environment, w.Lane, w.Worker, action)
	const grantSQL = `INSERT INTO task_runtime.background_task_grants VALUES
 ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,now()-interval '1 minute',now()+interval '5 minutes',NULL)`
	r := task.Config.Ref
	dispatchFixtureExec(t, ctx, db, grantSQL, w.Tenant, w.Environment, w.Lane, w.Worker, action,
		task.Owner.Employee, task.Input.Project, task.TaskID, task.AttemptID, r.ID, r.Version, r.Digest)
}

func seedModelAuthorization(t *testing.T, ctx context.Context, db *sql.DB, task WorkerTaskScope,
	in RuntimeAuthorizationInput,
) {
	t.Helper()
	const q = `INSERT INTO task_runtime.background_model_authorizations
 (tenant,environment,lane,worker,employee,project,task_id,attempt_id,config_id,config_version,config_digest,
  claim_id,epoch,holder_proof,audience,model_id,model_version,model_digest,binding,generation,
  authorization_ref,policy_revision,valid_from,valid_until)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,
 'decision-a','revision-a',now()-interval '1 minute',now()+interval '5 minutes')`
	r, f := task.Config.Ref, task.Config.Fences[0]
	dispatchFixtureExec(t, ctx, db, q, in.Tenant, in.Environment, in.Lane, in.Worker, in.Employee,
		task.Input.Project, in.Task, in.Attempt, r.ID, r.Version, r.Digest, in.Claim, in.Epoch, in.Proof, in.Audience,
		f.Resource.ID, f.Resource.Version, f.Resource.Digest, f.Binding, f.Generation)
}

func assertModelDecision(t *testing.T, got RuntimeAuthorizationDecision, err, want error) {
	t.Helper()
	expectErr(t, err, want)
	if want != nil && got != (RuntimeAuthorizationDecision{}) {
		t.Fatalf("negative result carried an authorization: %+v", got)
	}
	if want == nil && (got.Authorization != "decision-a" || got.Policy != "revision-a") {
		t.Fatalf("unexpected stored decision: %+v", got)
	}
}

func TestPostgresModelAuthorization(t *testing.T) {
	ctx, owner, source := setupBackgroundDispatch(t)
	w, task := backgroundPolicyTask()
	seedTaskAction(t, ctx, owner, w, task, "worker.claim")
	applyModelSchema(t, ctx, owner, source.db,
		"010_background_model_authorization.sql", "grant_background_model_authorization.sql")
	in := modelRequest(w, task)
	sel := []Selection{{Kind: "MODEL", Resource: task.Config.Model, Tools: []string{}}}
	check := func(want error) {
		t.Helper()
		got, err := source.AuthorizeRuntime(ctx, w, task, in, sel)
		assertModelDecision(t, got, err, want)
	}
	// 旧版领取授权迁移后仍有效，但不能自动升级为模型使用授权。
	expectErr(t, source.AuthorizeWorker(ctx, w, "worker.claim"), nil)
	expectErr(t, source.AuthorizeWorker(ctx, w, backgroundTargetAction), Forbidden)
	check(Forbidden)
	seedTaskAction(t, ctx, owner, w, task, backgroundTargetAction)
	check(Forbidden)
	seedModelAuthorization(t, ctx, owner, task, in)
	check(nil)
	checkModelAuthorizationScopes(t, ctx, source)
	checkModelAuthorizationRevocations(t, ctx, owner, check)
	// 权威切换到新版本后，仅新版本凭据可取得当前的持久决定。
	in.ExpectedPolicy = "revision-b"
	got, err := source.AuthorizeRuntime(ctx, w, task, in, sel)
	if err != nil || got != (RuntimeAuthorizationDecision{"decision-a", "revision-b"}) {
		t.Fatal(got, err)
	}
	for _, q := range []string{
		`UPDATE task_runtime.background_model_authorizations SET policy_revision='fake'`,
		`DELETE FROM task_runtime.background_model_authorizations`,
	} {
		if _, err := source.db.ExecContext(ctx, q); err == nil {
			t.Fatal("reader can mutate target authorization")
		}
	}
	const visible = `SELECT EXISTS(SELECT 1 FROM task_runtime.background_model_authorizations)`
	if ok, err := source.read(ctx, w.Tenant+"X", visible); ok || err != nil {
		t.Fatal("RLS leaked target grant", ok, err)
	}
	dispatchFixtureExec(t, ctx, owner, `DROP TABLE task_runtime.background_model_authorizations`)
	check(PolicyDown)
}

func checkModelAuthorizationScopes(t *testing.T, ctx context.Context, source *PostgresBackgroundDispatch) {
	t.Helper()
	for _, tc := range []struct {
		name string
		edit func(*WorkerPrincipal, *WorkerTaskScope, *RuntimeAuthorizationInput, *Selection)
	}{
		{"holder", func(_ *WorkerPrincipal, _ *WorkerTaskScope, in *RuntimeAuthorizationInput, _ *Selection) {
			in.Proof += "X"
		}},
		{"audience", func(_ *WorkerPrincipal, _ *WorkerTaskScope, in *RuntimeAuthorizationInput, _ *Selection) {
			in.Audience += "X"
		}},
		{"claim", func(_ *WorkerPrincipal, _ *WorkerTaskScope, in *RuntimeAuthorizationInput, _ *Selection) {
			in.Claim += "X"
		}},
		{"epoch", func(_ *WorkerPrincipal, _ *WorkerTaskScope, in *RuntimeAuthorizationInput, _ *Selection) {
			in.Epoch++
		}},
		{"policy", func(_ *WorkerPrincipal, _ *WorkerTaskScope, in *RuntimeAuthorizationInput, _ *Selection) {
			in.ExpectedPolicy += "X"
		}},
		{"employee", func(_ *WorkerPrincipal, _ *WorkerTaskScope, in *RuntimeAuthorizationInput, _ *Selection) {
			in.Employee += "X"
		}},
		{"tenant", func(w *WorkerPrincipal, task *WorkerTaskScope, in *RuntimeAuthorizationInput, _ *Selection) {
			w.Tenant += "X"
			task.Owner.Tenant, in.Tenant = w.Tenant, w.Tenant
		}},
		{"generation", func(_ *WorkerPrincipal, task *WorkerTaskScope, _ *RuntimeAuthorizationInput, _ *Selection) {
			task.Config.Fences[0].Generation++
		}},
		{"binding", func(_ *WorkerPrincipal, task *WorkerTaskScope, _ *RuntimeAuthorizationInput, _ *Selection) {
			task.Config.Fences[0].Binding += "X"
		}},
		{"model version", func(_ *WorkerPrincipal, task *WorkerTaskScope, _ *RuntimeAuthorizationInput, s *Selection) {
			task.Config.Model.Version += "X"
			task.Config.Fences[0].Resource, s.Resource = task.Config.Model, task.Config.Model
		}},
		{"MCP", func(_ *WorkerPrincipal, _ *WorkerTaskScope, in *RuntimeAuthorizationInput, _ *Selection) {
			in.Kind, in.Resources = "MCP_GATEWAY", []string{"mcp"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, task := backgroundPolicyTask()
			in := modelRequest(w, task)
			sel := Selection{Kind: "MODEL", Resource: task.Config.Model, Tools: []string{}}
			tc.edit(&w, &task, &in, &sel)
			got, err := source.AuthorizeRuntime(ctx, w, task, in, []Selection{sel})
			assertModelDecision(t, got, err, Forbidden)
		})
	}
}

func checkModelAuthorizationRevocations(t *testing.T, ctx context.Context, owner *sql.DB, check func(error)) {
	t.Helper()
	for _, table := range []string{"background_worker_actions", "background_task_grants",
		"background_model_authorizations"} {
		t.Run(table+" revoked", func(t *testing.T) {
			prefix := "UPDATE task_runtime." + table
			dispatchFixtureExec(t, ctx, owner, prefix+" SET revoked_at=now() WHERE action='runtime.target.authorize'")
			check(Forbidden)
			dispatchFixtureExec(t, ctx, owner, prefix+" SET revoked_at=NULL")
			check(nil)
		})
	}
	for _, tc := range []struct{ name, from, until string }{
		{"expired", "-2 minutes", "-1 minute"}, {"future", "1 minute", "2 minutes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const q = `UPDATE task_runtime.background_model_authorizations
 SET valid_from=now()+$1::text::interval,valid_until=now()+$2::text::interval`
			dispatchFixtureExec(t, ctx, owner, q, tc.from, tc.until)
			check(Forbidden)
		})
	}
	dispatchFixtureExec(t, ctx, owner, `UPDATE task_runtime.background_model_authorizations
 SET valid_from=now()-interval '1 minute',valid_until=now()+interval '5 minutes',policy_revision='revision-b'`)
	check(Forbidden)
}

func TestPostgresModelAuthorizationWithWorker(t *testing.T) {
	ctx, owner, db, reader := fixture(t, true, true)
	applyModelSchema(t, ctx, owner, reader, "004_worker_claims.sql", "grant_worker_runtime.sql",
		"006_background_dispatch.sql", "grant_background_dispatch.sql",
		"010_background_model_authorization.sql", "grant_background_model_authorization.sql")
	a, evidence := &testAuthority{}, &workerFixtureAuthority{}
	s, err := NewWithResults(db, a, time.Minute, &testLeaseAuthority{}, time.Minute, &testResults{})
	if err != nil {
		t.Fatal(err)
	}
	worker, err := NewWorkerServiceWithResults(s, evidence, time.Minute, evidence)
	if err != nil {
		t.Fatal(err)
	}
	in := testInput()
	in.Mode, in.Resources = "BACKGROUND", []Selection{}
	preview, err := s.Preview(ctx, principal, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Start(ctx, principal, "model-authorize-create", Submit{in, preview.Digest}); err != nil {
		t.Fatal(err)
	}
	pull, err := worker.Pull(ctx, wp, "model-authorize-claim")
	if err != nil || pull.Claim == nil || pull.Config == nil {
		t.Fatal(pull, err)
	}
	c := pull.Claim
	facts, err := a.Resolve(ctx, principal, resolution(in))
	if err != nil {
		t.Fatal(err)
	}
	task := WorkerTaskScope{principal, c.Task, c.Attempt, in, Config{Ref: *pull.Config, ConfigFacts: facts}}
	request := modelRequest(wp, task)
	request.Claim, request.Epoch = c.ID, c.Epoch
	source, err := NewPostgresBackgroundDispatch(reader)
	if err != nil {
		t.Fatal(err)
	}
	input := &assessmentFixture{f: AssessmentFacts{Modes: []string{"BACKGROUND"}, Missing: []string{},
		Issues: []Issue{}, Outputs: []string{}, Groups: []string{}, Unit: "TOKEN"}}
	policy, err := NewBackgroundModelPolicy(source, evidence, input, a)
	if err != nil {
		t.Fatal(err)
	}
	worker, err = NewWorkerServiceWithResults(s, policy, time.Minute, evidence)
	if err != nil {
		t.Fatal(err)
	}
	check := func(q RuntimeAuthorizationInput, want error) {
		t.Helper()
		got, err := worker.CheckRuntimeAuthorization(ctx, q, source)
		assertModelDecision(t, got.RuntimeAuthorizationDecision, err, want)
	}
	issue, exchange, renew := request, request, request
	issue.Phase, issue.Credential, issue.Delegation, issue.ExpectedPolicy = "ISSUE", "", "", ""
	exchange.Phase, exchange.Credential = "EXCHANGE", ""
	renew.Phase = "RENEW"
	stages := []RuntimeAuthorizationInput{request, issue, exchange, renew}
	checkAll := func(want error) {
		for _, q := range stages {
			check(q, want)
		}
	}
	checkAll(Forbidden)
	seedTaskAction(t, ctx, owner, wp, task, backgroundTargetAction)
	checkAll(Forbidden)
	seedModelAuthorization(t, ctx, owner, task, request)
	checkAll(nil)
	for _, q := range stages {
		checkModelAuthorizationHTTP(t, worker, source, q)
		checkWorkerModelFences(t, q, check)
	}
	for _, q := range []RuntimeAuthorizationInput{request, exchange, renew} {
		q.ExpectedPolicy = "old-revision"
		check(q, Forbidden)
	}
	bad := issue
	bad.Credential = "fabricated"
	check(bad, Invalid)
	bad = exchange
	bad.Delegation = ""
	check(bad, Invalid)
	bad = renew
	bad.Credential = ""
	check(bad, Invalid)
	dispatchFixtureExec(t, ctx, owner, `UPDATE task_runtime.background_model_authorizations SET revoked_at=now()`)
	checkAll(Forbidden)
	dispatchFixtureExec(t, ctx, owner, `UPDATE task_runtime.background_model_authorizations SET revoked_at=NULL`)
	checkAll(nil)
	// ISSUE reads the new persisted revision; an existing delegation cannot follow it.
	dispatchFixtureExec(t, ctx, owner, `UPDATE task_runtime.background_model_authorizations SET policy_revision='revision-b'`)
	got, err := worker.CheckRuntimeAuthorization(ctx, issue, source)
	if err != nil || got.RuntimeAuthorizationDecision != (RuntimeAuthorizationDecision{"decision-a", "revision-b"}) {
		t.Fatal(got, err)
	}
	for _, q := range []RuntimeAuthorizationInput{request, exchange, renew} {
		check(q, Forbidden)
	}
	dispatchFixtureExec(t, ctx, owner, `ALTER TABLE task_runtime.background_model_authorizations RENAME TO unavailable_model_authorizations`)
	checkAll(PolicyDown)
	dispatchFixtureExec(t, ctx, owner, `ALTER TABLE task_runtime.unavailable_model_authorizations RENAME TO background_model_authorizations`)
	if _, err := s.Cancel(ctx, principal, "model-authorize-cancel", c.Task, "cancel"); err != nil {
		t.Fatal(err)
	}
	checkAll(Conflict)
}

// TestPostgresBackgroundModelCompletion 用同一任务串起领取、计量、终态与成果读回。
// 任务准入、供应商响应和成果证据使用隔离夹具，不读取正式凭据。
func checkModelAuthorizationHTTP(t *testing.T, worker *WorkerService, source *PostgresBackgroundDispatch,
	in RuntimeAuthorizationInput,
) {
	t.Helper()
	cert, pool, proof := workerRuntimeTestCertificate(t)
	other, _, _ := workerRuntimeTestCertificate(t)
	leaf, err := x509.ParseCertificate(other.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	pool.AddCert(leaf) // Trusted by TLS, but not by the route's pinned Identity peer.
	mux := http.NewServeMux()
	if err := worker.MountRuntimeAuthorization(mux, proof, source); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(mux)
	server.TLS = &tls.Config{ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool, MinVersion: tls.VersionTLS13}
	server.StartTLS()
	defer server.Close()
	client := server.Client()
	client.Transport.(*http.Transport).TLSClientConfig.Certificates = []tls.Certificate{cert}
	body, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, server.URL+"/internal/v1/worker-runtime-authorizations",
		strings.NewReader(string(body)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Request-ID", "model-authorization-check")
	response, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var result struct {
		Code int                        `json:"code"`
		Data RuntimeAuthorizationResult `json:"data"`
	}
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil || response.StatusCode != 200 ||
		result.Code != 0 || digest(result.Data.Request) != digest(in) {
		t.Fatal(response.StatusCode, result, err)
	}
	assertModelDecision(t, result.Data.RuntimeAuthorizationDecision, nil, nil)
	wrongTransport := client.Transport.(*http.Transport).Clone()
	wrongTransport.TLSClientConfig.Certificates = []tls.Certificate{other}
	defer wrongTransport.CloseIdleConnections()
	wrongClient := &http.Client{Transport: wrongTransport}
	wrongReq, err := http.NewRequest(http.MethodPost, req.URL.String(), strings.NewReader(string(body)))
	if err != nil {
		t.Fatal(err)
	}
	wrongReq.Header = req.Header.Clone()
	wrongResponse, err := wrongClient.Do(wrongReq)
	if err != nil {
		t.Fatal(err)
	}
	wrongResponse.Body.Close()
	if wrongResponse.StatusCode != 403 {
		t.Fatalf("wrong identity certificate accepted: %d", wrongResponse.StatusCode)
	}
	if in.Phase != "ISSUE" {
		return
	}
	for _, invalid := range []string{
		strings.Replace(string(body), `"phase":"ISSUE"`, `"phase":""`, 1),
		strings.Replace(string(body), `"phase":"ISSUE"`, `"phase":null`, 1),
		strings.Replace(string(body), `"phase":"ISSUE"`, `"Phase":"ISSUE"`, 1),
		strings.Replace(string(body), `"phase":"ISSUE"`, `"phase":"UNKNOWN"`, 1),
		strings.Replace(string(body), `"credential_id":""`, `"credential_id":null`, 1),
		strings.Replace(string(body), `"credential_id":"",`, "", 1),
	} {
		req, err := http.NewRequest(http.MethodPost, req.URL.String(), strings.NewReader(invalid))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Request-ID", "invalid-phase-check")
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 400 {
			t.Fatalf("invalid phase fields accepted: %d", res.StatusCode)
		}
	}
}

func checkWorkerModelFences(t *testing.T, request RuntimeAuthorizationInput,
	check func(RuntimeAuthorizationInput, error),
) {
	t.Helper()
	for _, tc := range []struct {
		name string
		edit func(*RuntimeAuthorizationInput)
	}{
		{"epoch", func(q *RuntimeAuthorizationInput) { q.Epoch++ }},
		{"employee", func(q *RuntimeAuthorizationInput) { q.Employee += "X" }},
		{"attempt", func(q *RuntimeAuthorizationInput) { q.Attempt += "X" }},
		{"config", func(q *RuntimeAuthorizationInput) { q.Config.Version += "X" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := request
			tc.edit(&q)
			check(q, Conflict)
		})
	}
}
