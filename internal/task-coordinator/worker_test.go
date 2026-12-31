package taskcoordinator

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

type executionReadAuthFunc func(context.Context, WorkerExecutionReadCredentials) (WorkerPrincipal, error)

func (f executionReadAuthFunc) AuthenticateWorkerExecutionRead(ctx context.Context, c WorkerExecutionReadCredentials) (WorkerPrincipal, error) {
	return f(ctx, c)
}

func TestWorkerExecutionReadMountCredentialBoundary(t *testing.T) {
	leaf := &x509.Certificate{Raw: []byte("fixture leaf")}
	state := &tls.ConnectionState{HandshakeComplete: true, Version: tls.VersionTLS13,
		PeerCertificates: []*x509.Certificate{leaf}, VerifiedChains: [][]*x509.Certificate{{leaf}}}
	proof := sha256.Sum256(leaf.Raw)
	digest := "sha256:" + strings.Repeat("a", 64)
	binding := "/internal/v1/tasks/task-a/attempts/attempt-a/execution-binding?claim_id=claim-a&epoch=2"
	config := "/internal/v1/runtime-configs/config-a/versions/v1?task_id=task-a&attempt_id=attempt-a&claim_id=claim-a&epoch=2&digest=" + digest
	for _, tc := range []struct {
		name, path, audience string
		verified             bool
		status               int
	}{
		{"binding", binding, "taskRecovery", true, 403},
		{"config", config + "&phase=EXECUTE", "runtimeRead", true, 403},
		{"confirm", config + "&phase=CONFIRM", "", true, 401},
		{"unverified", binding, "", false, 401},
		{"no-claim", config + "&phase=EXECUTE&epoch=3", "", true, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			calls := 0
			w := &WorkerService{task: &Service{}}
			if err := w.MountWorkerExecutionReads(mux, executionReadAuthFunc(func(_ context.Context, got WorkerExecutionReadCredentials) (WorkerPrincipal, error) {
				calls++
				want := WorkerExecutionReadCredentials{Bearer: "read-credential", Audience: tc.audience,
					CertificateProof: base64.RawURLEncoding.EncodeToString(proof[:]), Task: "task-a", Attempt: "attempt-a", Claim: "claim-a", Epoch: 2}
				if got != want {
					t.Errorf("incorrect claim or transport evidence: %+v", got)
				}
				return WorkerPrincipal{}, Forbidden
			})); err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.Header.Set("Authorization", "Bearer read-credential")
			if tc.verified {
				req.TLS = state
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != tc.status || (calls == 1) != (tc.audience != "") || calls > 1 {
				t.Fatalf("status=%d calls=%d body=%s", rec.Code, calls, rec.Body.String())
			}
		})
	}
}

func TestWorkerExecutionReadAgainstIdentityFixture(t *testing.T) {
	path := os.Getenv("WORKER_EXECUTION_READ_WIRE_FIXTURE")
	if path == "" {
		t.Skip("explicit Identity execution read fixture required")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Origin, CA, Certificate, Key, Proof, Recovery, Runtime   string
		WrongCertificate, WrongKey, ReaderCertificate, ReaderKey string
		Binding                                                  executionReadBinding
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	cert := func(c, k string) tls.Certificate {
		t.Helper()
		out, err := tls.X509KeyPair([]byte(c), []byte(k))
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	client := func(c, k string) *IdentityWorkerRuntime {
		t.Helper()
		p, err := NewIdentityWorkerRuntime(f.Origin, []byte(f.CA), cert(c, k))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	ctx := context.Background()
	p := client(f.Certificate, f.Key)
	q := WorkerExecutionReadCredentials{Bearer: f.Recovery, Audience: "taskRecovery", CertificateProof: f.Proof,
		Task: f.Binding.Task, Attempt: f.Binding.Attempt, Claim: f.Binding.Claim, Epoch: f.Binding.Epoch}
	want := WorkerPrincipal{"tenant", "env", "lane", "worker"}
	for _, x := range []WorkerExecutionReadCredentials{q, {Bearer: f.Runtime, Audience: "runtimeRead",
		CertificateProof: q.CertificateProof, Task: q.Task, Attempt: q.Attempt, Claim: q.Claim, Epoch: q.Epoch}} {
		if got, err := p.AuthenticateWorkerExecutionRead(ctx, x); err != nil || got != want {
			t.Fatal(got, err)
		}
	}
	for _, change := range []func(*WorkerExecutionReadCredentials){
		func(x *WorkerExecutionReadCredentials) { x.Audience = "runtimeRead" },
		func(x *WorkerExecutionReadCredentials) { x.Epoch++ },
		func(x *WorkerExecutionReadCredentials) { x.CertificateProof = coordinationWireProof },
	} {
		bad := q
		change(&bad)
		if got, err := p.AuthenticateWorkerExecutionRead(ctx, bad); err != Unauthorized || got != (WorkerPrincipal{}) {
			t.Fatal("invalid credential received scope", got, err)
		}
	}
	if _, err := p.ReadWorkerRuntime(ctx, f.Recovery, f.Proof); err != Unauthorized {
		t.Fatal("legacy endpoint accepted read credential", err)
	}
	if _, err := client(f.WrongCertificate, f.WrongKey).AuthenticateWorkerExecutionRead(ctx, q); err != PolicyDown {
		t.Fatal("unexpected result from wrong Governance peer", err)
	}
	testLiveReadRouteDenials(t, p, q, cert(f.ReaderCertificate, f.ReaderKey))
}

type executionReadPlanFixture struct{ *testAuthority }

type executionReadWorkerFixture struct{ *workerFixtureAuthority }

func (executionReadWorkerFixture) SupportsHarnessPlan(_ context.Context, w WorkerPrincipal, profile Ref, schema int) (bool, error) {
	return w.Tenant == "tenant" && (w.Environment == "env" || w.Environment == "test") &&
		w.Lane == "lane" && w.Worker == "worker" && profile == ref("runtime-profile") && schema == 1, nil
}

func (a executionReadPlanFixture) Resolve(ctx context.Context, p Principal, r ResolutionInput) (ConfigFacts, error) {
	f, err := a.testAuthority.Resolve(ctx, p, r)
	if err != nil {
		return f, err
	}
	profile, prompt := ref("runtime-profile"), ref("platform-prompt")
	f.HarnessPlan = &HarnessPlan{SchemaVersion: 1, RuntimeProfile: profile, PlatformPrompt: prompt,
		TemplateVars: map[string]any{}, BuiltinTools: []string{},
		ArtifactFences: []Fence{{profile, "profile-binding", 1}, {prompt, "prompt-binding", 1}}}
	return f, nil
}

// Run only as a subprocess of the Identity pgstore test. The private pipe carries
// coordinates, never credentials; tokens are minted on demand by the real caller.
func TestPostgresExecutionReadAgainstIdentityProcess(t *testing.T) {
	path := os.Getenv("WORKER_TASK_EXECUTION_READ_FIXTURE")
	if path == "" {
		t.Skip("requires the Identity process and test pipe")
	}
	if os.Getenv("TASK_TEST_POSTGRES_DSN") == "" {
		t.Fatal("missing disposable Governance database configuration")
	}
	var f struct {
		Origin, CA, Certificate, Key, ReaderCertificate string
		TargetCertificate, HolderProof                  string
	}
	raw, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(raw, &f) != nil {
		t.Fatal("invalid execution read fixture", err)
	}
	peer, err := tls.X509KeyPair([]byte(f.Certificate), []byte(f.Key))
	if err != nil {
		t.Fatal(err)
	}
	auth, err := NewIdentityWorkerRuntime(f.Origin, []byte(f.CA), peer)
	if err != nil {
		t.Fatal(err)
	}
	ctx, owner, db, reader := fixture(t, true, true)
	applyModelSchema(t, ctx, owner, reader, "004_worker_claims.sql", "grant_worker_runtime.sql")
	a := executionReadPlanFixture{&testAuthority{}}
	s, err := NewWithResults(db, a, time.Minute,
		&testLeaseAuthority{}, time.Minute, &testResults{})
	if err != nil {
		t.Fatal(err)
	}
	evidence := executionReadWorkerFixture{&workerFixtureAuthority{}}
	worker, err := NewWorkerServiceWithResults(s, evidence, time.Minute, evidence)
	if err != nil {
		t.Fatal(err)
	}
	p := principal
	p.Tenant, p.Environment, p.Lane = "tenant", "env", "lane"
	if f.TargetCertificate != "" {
		p.Environment = "test" // Identity's managed-session fixture scope.
	}
	w := WorkerPrincipal{p.Tenant, p.Environment, p.Lane, "worker"}
	in := testInput()
	in.Mode, in.Resources = "BACKGROUND", []Selection{}
	preview, err := s.Preview(ctx, p, in)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := s.Start(ctx, p, "execution-read-positive-submit", Submit{in, preview.Digest})
	if err != nil {
		t.Fatal(err)
	}
	pull, err := worker.Pull(ctx, w, "execution-read-positive-claim")
	if err != nil || pull.Claim == nil || pull.Config == nil || pull.Claim.Task != receipt.Task {
		t.Fatal("persistent claim not obtained", err)
	}
	mux, roots := http.NewServeMux(), x509.NewCertPool()
	if !roots.AppendCertsFromPEM([]byte(f.ReaderCertificate)) {
		t.Fatal("bad reader CA")
	}
	if err := worker.MountWorkerExecutionReads(mux, auth); err != nil {
		t.Fatal(err)
	}
	var rotatePolicy func()
	if f.TargetCertificate != "" {
		applyModelSchema(t, ctx, owner, reader, "006_background_dispatch.sql", "grant_background_dispatch.sql",
			"010_background_model_authorization.sql", "grant_background_model_authorization.sql")
		block, _ := pem.Decode([]byte(f.TargetCertificate))
		if block == nil || !roots.AppendCertsFromPEM([]byte(f.TargetCertificate)) || f.HolderProof == "" {
			t.Fatal("missing target authorization transport or holder")
		}
		hash := sha256.Sum256(block.Bytes)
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
		targetWorker, err := NewWorkerServiceWithResults(s, policy, time.Minute, evidence)
		if err != nil {
			t.Fatal(err)
		}
		if err := targetWorker.MountRuntimeAuthorization(mux, base64.RawURLEncoding.EncodeToString(hash[:]), source); err != nil {
			t.Fatal(err)
		}
		facts, err := a.Resolve(ctx, p, resolution(in))
		if err != nil {
			t.Fatal(err)
		}
		c := pull.Claim
		task := WorkerTaskScope{p, c.Task, c.Attempt, in, Config{Ref: *pull.Config, ConfigFacts: facts}}
		q := modelRequest(w, task)
		q.Claim, q.Epoch, q.Proof, q.Audience = c.ID, c.Epoch, f.HolderProof, "model"
		seedTaskAction(t, ctx, owner, w, task, backgroundTargetAction)
		seedModelAuthorization(t, ctx, owner, task, q)
		q.Phase, q.Credential, q.Delegation, q.ExpectedPolicy = "ISSUE", "", "", ""
		if result, err := targetWorker.CheckRuntimeAuthorization(ctx, q, source); err != nil || result.Policy != "revision-a" {
			t.Fatalf("seeded Governance target authorization unavailable: %v", err)
		}
		rotatePolicy = func() {
			dispatchFixtureExec(t, ctx, owner, `UPDATE task_runtime.background_model_authorizations
			 SET policy_revision='revision-b' WHERE task_id=$1 AND claim_id=$2`, c.Task, c.ID)
		}
	}
	servePersistentExecutionRead(t, ctx, s, p, pull, mux, roots, rotatePolicy)
}

func servePersistentExecutionRead(t *testing.T, ctx context.Context, s *Service,
	principal Principal, pull WorkerPull, mux *http.ServeMux, roots *x509.CertPool, rotatePolicy func(),
) {
	t.Helper()
	srv := httptest.NewUnstartedServer(mux)
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots}
	srv.StartTLS()
	defer srv.Close()
	pipe := os.NewFile(3, "execution-read-coordinates")
	if pipe == nil {
		t.Fatal("missing coordinate pipe")
	}
	defer pipe.Close()
	out := json.NewEncoder(pipe)
	in := json.NewDecoder(os.Stdin)
	if err := out.Encode(struct {
		Origin, CA, Employee string
		Claim                *Claim
		Config               *Ref
	}{srv.URL, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})),
		principal.Employee, pull.Claim, pull.Config}); err != nil {
		t.Fatal(err)
	}
	if rotatePolicy != nil {
		var control string
		if err := in.Decode(&control); err != nil || control != "rotate-policy" {
			t.Fatal("missing policy rotation command", err)
		}
		rotatePolicy()
		if err := out.Encode("policy-rotated"); err != nil {
			t.Fatal(err)
		}
	}
	var control string
	if err := in.Decode(&control); err != nil || control != "cancel" {
		t.Fatal("lost test synchronization", err)
	}
	if _, err := s.Cancel(ctx, principal, "execution-read-positive-cancel", pull.Claim.Task, "cancel"); err != nil {
		t.Fatal(err)
	}
	if err := out.Encode("cancelled"); err != nil {
		t.Fatal(err)
	}
	if err := in.Decode(&control); err != nil || control != "done" {
		t.Fatal("missing readback verification", err)
	}
}

func testLiveReadRouteDenials(t *testing.T, auth *IdentityWorkerRuntime, q WorkerExecutionReadCredentials, cert tls.Certificate) {
	t.Helper()
	mux := http.NewServeMux()
	w := &WorkerService{task: &Service{}}
	if err := w.MountWorkerExecutionReads(mux, auth); err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	s := httptest.NewUnstartedServer(mux)
	s.TLS = &tls.Config{ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool, MinVersion: tls.VersionTLS13}
	s.StartTLS()
	defer s.Close()
	client := s.Client()
	client.Transport.(*http.Transport).TLSClientConfig.Certificates = []tls.Certificate{cert}
	for _, path := range []string{
		"/internal/v1/tasks/" + q.Task + "/attempts/" + q.Attempt + "/execution-binding?claim_id=" + q.Claim + "&epoch=5",
		"/internal/v1/runtime-configs/config/versions/v1?task_id=" + q.Task + "&attempt_id=" + q.Attempt +
			"&claim_id=" + q.Claim + "&epoch=4&phase=EXECUTE&digest=sha256:" + strings.Repeat("a", 64),
	} {
		req, err := http.NewRequest(http.MethodGet, s.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+q.Bearer)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatal("expected read route rejection", res.StatusCode)
		}
	}
}

const coordinationWirePath = "/internal/v1/identity/worker-runtime-verifications"
const coordinationWireBearer = "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBA"
const coordinationWireProof = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
const coordinationWireInput = `{"certificate_thumbprint":"` + coordinationWireProof +
	`","worker_bearer":"` + coordinationWireBearer + `"}`
const coordinationWireOK = `{"code":0,"message":"success","data":{"subject_kind":"WORKER",` +
	`"audience":"workerRuntime","tenant_id":"tenant-a","environment_ref":"test","lane_key":"lane-a",` +
	`"worker_ref":"worker-1","certificate_thumbprint":"` + coordinationWireProof + `"}}`

// Exercise the production HTTP client against standalone fixed response bytes, not a shared Go wire type.
type coordinationWireReply struct {
	status int
	body   string
	header string
}

func testIdentityCoordinationClient(
	t *testing.T, reply *atomic.Pointer[coordinationWireReply], calls *atomic.Int32,
) *IdentityWorkerRuntime {
	t.Helper()
	cert, roots, _ := workerRuntimeTestCertificate(t)
	var lastID atomic.Value
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, err := io.ReadAll(r.Body)
		ids := r.Header.Values("X-Request-ID")
		if r.Method != "POST" || r.URL.RequestURI() != coordinationWirePath ||
			string(body) != coordinationWireInput || err != nil || len(ids) != 1 || !id(ids[0]) ||
			r.Header.Get("Authorization") != "" ||
			r.Header.Get("X-Task-Delegation") != "" || r.Header.Get("Idempotency-Key") != "" ||
			r.TLS.Version != tls.VersionTLS13 || len(r.TLS.VerifiedChains) == 0 {
			t.Error("unexpected credential request or transport")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if last := lastID.Swap(ids[0]); last == ids[0] {
			t.Error("correlation reused on a fresh read")
		}
		v := reply.Load()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Request-ID", ids[0])
		switch v.header {
		case "wrong-id":
			w.Header().Set("X-Request-ID", "not-the-current-request")
		case "duplicate-id":
			w.Header().Add("X-Request-ID", ids[0])
		case "cache":
			w.Header().Set("Cache-Control", "max-age=60")
		case "redirect":
			w.Header().Set("Location", "/should-not-follow")
		}
		w.WriteHeader(v.status)
		_, _ = io.WriteString(w, v.body)
	}))
	s.TLS = &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots}
	s.StartTLS()
	t.Cleanup(s.Close)
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})
	client, err := NewIdentityWorkerRuntime(s.URL, ca, cert)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.client.CloseIdleConnections)
	return client
}

func TestIdentityWorkerRuntimeWire(t *testing.T) {
	var reply atomic.Pointer[coordinationWireReply]
	var calls atomic.Int32
	client := testIdentityCoordinationClient(t, &reply, &calls)
	const invalid = `{"code":401001,"message":"rejected","data":null}`
	const expired = `{"code":401002,"message":"rejected","data":null}`
	const unavailable = `{"code":503002,"message":"unavailable","data":null}`
	for _, tc := range []struct {
		name string
		r    coordinationWireReply
		want Fault
	}{
		{"active", coordinationWireReply{200, coordinationWireOK, ""}, 0},
		{"revoked live read", coordinationWireReply{401, invalid, ""}, Unauthorized},
		{"confirmed expiry", coordinationWireReply{401, expired, ""}, CredentialExpired},
		{"uncorrelated expiry", coordinationWireReply{401, expired, "wrong-id"}, PolicyDown},
		{"duplicate correlation", coordinationWireReply{200, coordinationWireOK, "duplicate-id"}, PolicyDown},
		{"cacheable success", coordinationWireReply{200, coordinationWireOK, "cache"}, PolicyDown},
		{"service peer rejected", coordinationWireReply{403, invalid, ""}, PolicyDown},
		{"authority down", coordinationWireReply{503, unavailable, ""}, PolicyDown},
		{"redirect", coordinationWireReply{307, "", "redirect"}, PolicyDown},
		{"wrong thumbprint", coordinationWireReply{
			200, strings.Replace(coordinationWireOK, coordinationWireProof, coordinationWireBearer, 1), "",
		}, PolicyDown},
		{"wrong audience", coordinationWireReply{
			200, strings.Replace(coordinationWireOK, "workerRuntime", "taskRecovery", 1), "",
		}, PolicyDown},
		{"duplicate code", coordinationWireReply{401, `{"code":401002,` + invalid[1:], ""}, PolicyDown},
		{"missing data", coordinationWireReply{401, `{"code":401002,"message":"rejected"}`, ""}, PolicyDown},
		{"trailing payload", coordinationWireReply{200, coordinationWireOK + " {}", ""}, PolicyDown},
		{"oversized response", coordinationWireReply{
			200, coordinationWireOK + strings.Repeat(" ", 4096), "",
		}, PolicyDown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reply.Store(&tc.r)
			before := calls.Load()
			ctx := context.Background()
			got, err := client.ReadWorkerRuntime(ctx, coordinationWireBearer, coordinationWireProof)
			if tc.want == 0 {
				if err != nil || !got.Active || got.CertificateProof != coordinationWireProof ||
					got.Principal != (WorkerPrincipal{"tenant-a", "test", "lane-a", "worker-1"}) {
					t.Fatal("invalid active authority result", err)
				}
			} else if !errors.Is(err, tc.want) || got != (WorkerRuntimeFact{}) {
				t.Fatalf("not failed closed: error=%v want=%v", err, tc.want)
			}
			if calls.Load()-before != 1 {
				t.Fatal("credential request was retried or redirected")
			}
		})
	}
	before := calls.Load()
	_, err := client.ReadWorkerRuntime(context.Background(), coordinationWireBearer, "not-a-thumbprint")
	if !errors.Is(err, Unauthorized) || calls.Load() != before {
		t.Fatal("malformed proof was sent to Identity")
	}
}

// Identity's PostgreSQL test invokes the same production client from a separate module/process.
func TestIdentityWorkerRuntimeAgainstIdentityFixture(t *testing.T) {
	path := os.Getenv("WORKER_COORDINATION_WIRE_FIXTURE")
	if path == "" {
		t.Skip("run from Identity's PostgreSQL coordination wire test")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Origin, CA, Certificate, Key, Bearer, Proof string
		Expected                                    Fault
	}
	if json.Unmarshal(raw, &fixture) != nil {
		t.Fatal("invalid coordination fixture configuration")
	}
	cert, err := tls.X509KeyPair([]byte(fixture.Certificate), []byte(fixture.Key))
	if err != nil {
		t.Fatal(err)
	}
	client, err := NewIdentityWorkerRuntime(fixture.Origin, []byte(fixture.CA), cert)
	if err != nil {
		t.Fatal(err)
	}
	defer client.client.CloseIdleConnections()
	got, err := client.ReadWorkerRuntime(context.Background(), fixture.Bearer, fixture.Proof)
	if fixture.Expected == 0 {
		want := WorkerPrincipal{"tenant", "env", "lane", "instance"}
		if err != nil || !got.Active || got.Principal != want || got.CertificateProof != fixture.Proof {
			t.Fatal("active Identity fact did not cross the process boundary", err)
		}
	} else if !errors.Is(err, fixture.Expected) || got != (WorkerRuntimeFact{}) {
		t.Fatal("Identity revocation did not cross the process boundary", err)
	}
}

func TestWorkerCoordinationPilotMountBoundary(t *testing.T) {
	a := &workerFixtureAuthority{}
	// Result authority is deliberately present: the pilot must still omit both result routes.
	service := &WorkerService{task: &Service{}, auth: a, ttl: time.Minute, results: a}
	identity := &IdentityWorkerRuntime{client: &http.Client{}}
	for _, tc := range []struct {
		name   string
		worker *WorkerService
		client *IdentityWorkerRuntime
	}{
		{"missing coordinator", nil, identity},
		{"empty coordinator", &WorkerService{}, identity},
		{"missing identity client", service, nil},
		{"empty identity client", service, &IdentityWorkerRuntime{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.worker.MountCoordinationPilot(http.NewServeMux(), tc.client)
			if !errors.Is(err, Invalid) {
				t.Fatal("mount should fail before exposing routes", err)
			}
		})
	}
	mux := http.NewServeMux()
	if err := service.MountCoordinationPilot(mux, identity); err != nil {
		t.Fatal(err)
	}
	const taskClaim = "/internal/v1/worker-tasks/task-1/claims/claim-1"
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"POST", "/internal/v1/worker-claims", 401},
		{"GET", taskClaim, 401},
		{"POST", taskClaim + "/renewals", 401},
		{"POST", taskClaim + "/events", 404},
		{"POST", taskClaim + "/results", 404},
		{"GET", "/internal/v1/tasks/task-1/attempts/try-1/execution-binding", 404},
		{"GET", "/internal/v1/runtime-configs/config-1/versions/v1", 404},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
			if w.Code != tc.status {
				t.Fatalf("unexpected mount boundary: got %d, want %d", w.Code, tc.status)
			}
		})
	}
}

func TestWorkerExecutionPilotMountBoundary(t *testing.T) {
	a := &workerFixtureAuthority{}
	svc := &WorkerService{task: &Service{}, auth: a, ttl: time.Minute}
	identity := &IdentityWorkerRuntime{client: &http.Client{}}
	mux := http.NewServeMux()
	if err := svc.MountExecutionPilot(mux, identity); !errors.Is(err, Invalid) {
		t.Fatalf("must require result authority: %v", err)
	}
	svc.results = a
	if err := svc.MountExecutionPilot(mux, identity); err != nil {
		t.Fatal(err)
	}
	const claim = "/internal/v1/worker-tasks/task-1/claims/claim-1"
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"POST", "/internal/v1/worker-claims", 401},
		{"GET", claim, 401},
		{"POST", claim + "/renewals", 401},
		{"POST", claim + "/events", 401},
		{"POST", claim + "/results", 401},
		{"POST", "/internal/v1/worker/leases", 404},
		{"POST", "/internal/v1/worker-runtime-authorizations", 404},
		{"GET", "/internal/v1/tasks/task-1/attempts/try-1/execution-binding", 404},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
			if w.Code != tc.status {
				t.Fatalf("status=%d want=%d", w.Code, tc.status)
			}
		})
	}
}

type workerRuntimeReadFunc func(context.Context, string, string) (WorkerRuntimeFact, error)

func (f workerRuntimeReadFunc) ReadWorkerRuntime(
	ctx context.Context, bearer, certificateProof string,
) (WorkerRuntimeFact, error) {
	return f(ctx, bearer, certificateProof)
}

// Issue a local test certificate and pin it as the client's trust root at the server.
func workerRuntimeTestCertificate(t *testing.T) (tls.Certificate, *x509.CertPool, string) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(1), NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, leaf, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	digest := sha256.Sum256(der)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool,
		base64.RawURLEncoding.EncodeToString(digest[:])
}

func workerRuntimeTestAuthority(
	t *testing.T, proof string, revoked *atomic.Bool, reads *atomic.Int32,
) workerRuntimeReadFunc {
	t.Helper()
	return func(_ context.Context, token, certificateProof string) (WorkerRuntimeFact, error) {
		reads.Add(1)
		if certificateProof != proof {
			t.Error("authority did not receive verified TLS leaf proof")
		}
		fact := WorkerRuntimeFact{
			Principal: WorkerPrincipal{"tenant", "test", "lane", "worker"}, Subject: "WORKER",
			Audience: "workerRuntime", CertificateProof: proof, Active: !revoked.Load(),
		}
		switch token {
		case "valid":
		case "other-peer":
			fact.CertificateProof = "different-proof"
		case "recovery-token":
			fact.Audience = "taskRecovery"
		case "employee-token":
			fact.Subject = "EMPLOYEE"
		case "unscoped-token":
			fact.Principal.Lane = ""
		case "expired":
			return WorkerRuntimeFact{}, CredentialExpired
		case "down":
			return WorkerRuntimeFact{}, errors.New("private authority diagnostic")
		default:
			return WorkerRuntimeFact{}, Unauthorized
		}
		return fact, nil
	}
}

func TestWorkerRuntimeMTLSHTTP(t *testing.T) {
	certificate, pool, proof := workerRuntimeTestCertificate(t)
	var revoked atomic.Bool
	var reads atomic.Int32
	mux := http.NewServeMux()
	auth := MTLSWorkerRuntimeAuthenticator{Authority: workerRuntimeTestAuthority(t, proof, &revoked, &reads)}
	if err := (&WorkerService{}).Mount(mux, auth); err != nil {
		t.Fatal(err)
	}
	s := httptest.NewUnstartedServer(mux)
	s.TLS = &tls.Config{ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool, MinVersion: tls.VersionTLS13}
	s.StartTLS()
	defer s.Close()
	client := s.Client()
	client.Transport.(*http.Transport).TLSClientConfig.Certificates = []tls.Certificate{certificate}
	for _, tc := range []struct {
		name, token, delegation string
		revoked, duplicate      bool
		want                    Fault
		reads                   int32
	}{
		{name: "authenticated reaches parser", token: "valid", want: malformed, reads: 1},
		{name: "wrong certificate binding", token: "other-peer", want: Unauthorized, reads: 1},
		{name: "recovery token", token: "recovery-token", want: Unauthorized, reads: 1},
		{name: "employee token", token: "employee-token", want: Unauthorized, reads: 1},
		{name: "invalid workload scope", token: "unscoped-token", want: Unauthorized, reads: 1},
		{name: "confirmed expiry", token: "expired", want: CredentialExpired, reads: 1},
		{name: "authority failure", token: "down", want: PolicyDown, reads: 1},
		{name: "repeated bearer now revoked", token: "valid", revoked: true, want: Unauthorized, reads: 1},
		{name: "delegation rejected", token: "valid", delegation: "intro-ref", want: Unauthorized},
		{name: "duplicate bearer rejected", token: "valid", duplicate: true, want: Unauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			revoked.Store(tc.revoked)
			before := reads.Load()
			r := workerRuntimeTestRequest(t, s.URL, tc.token, "forged-header-proof")
			if tc.delegation != "" {
				r.Header.Set("X-Task-Delegation", tc.delegation)
			}
			if tc.duplicate {
				r.Header.Add("Authorization", "Bearer second")
			}
			res, err := client.Do(r)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			checkWorkerRuntimeError(t, res, tc.want)
			if got := reads.Load() - before; got != tc.reads {
				t.Fatalf("authority reads = %d, want %d", got, tc.reads)
			}
		})
	}
	r := workerRuntimeTestRequest(t, "http://localhost", "valid", proof)
	w := httptest.NewRecorder()
	before := reads.Load()
	mux.ServeHTTP(w, r)
	checkWorkerRuntimeError(t, w.Result(), Unauthorized)
	if reads.Load() != before {
		t.Fatal("authority was queried on plaintext with a forwarded certificate header")
	}
}

func workerRuntimeTestRequest(t *testing.T, origin, token, proof string) *http.Request {
	t.Helper()
	// A deliberately invalid body proves authenticated traffic reached the route parser without a DB fixture.
	r, err := http.NewRequest("POST", origin+"/internal/v1/worker-claims", strings.NewReader("{"))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("X-Forwarded-Client-Cert", proof)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Idempotency-Key", "test-mtls-worker-claim")
	return r
}

func checkWorkerRuntimeError(t *testing.T, res *http.Response, want Fault) {
	t.Helper()
	var body struct {
		Code    Fault
		Message string
		Data    any
	}
	err := json.NewDecoder(res.Body).Decode(&body)
	if err != nil || body.Code != want || res.StatusCode != int(want)/1000 || body.Data != nil ||
		strings.Contains(body.Message, "private authority diagnostic") {
		t.Fatalf("invalid safe error response: status=%d code=%d error=%v", res.StatusCode, body.Code, err)
	}
	if (want == Unauthorized || want == CredentialExpired) && res.Header.Get("WWW-Authenticate") != "Bearer" {
		t.Fatal("missing bearer challenge")
	}
}

type workerFixtureAuthority struct {
	expiredProof                      atomic.Int32
	down, denied, noCapacity, revoked atomic.Bool
	boots                             atomic.Int32
}

func (a *workerFixtureAuthority) AuthorizeWorker(_ context.Context, w WorkerPrincipal, action string) error {
	if a.revoked.Load() {
		return Forbidden
	}
	return nil
}
func (a *workerFixtureAuthority) Capacity(context.Context, WorkerPrincipal) (bool, error) {
	if a.down.Load() {
		return false, PolicyDown
	}
	return !a.noCapacity.Load(), nil
}
func (a *workerFixtureAuthority) Permit(_ context.Context, w WorkerPrincipal, scope WorkerTaskScope, action string) (bool, error) {
	p, in, c := scope.Owner, scope.Input, scope.Config
	if !id(scope.TaskID) || !id(scope.AttemptID) {
		return false, PolicyDown
	}
	if a.down.Load() {
		return false, PolicyDown
	}
	return !a.denied.Load() && w.Tenant == p.Tenant && w.Environment == p.Environment && w.Lane == p.Lane && in.Mode == "BACKGROUND" && c.Mode == "BACKGROUND", nil
}
func (a *workerFixtureAuthority) BootstrapWorker(_ context.Context, w WorkerPrincipal, b WorkerBinding) (string, error) {
	if b.Worker != w.Worker || b.Mode != "BACKGROUND" || b.Delegation != "" || b.Employee == "" || b.Epoch < 1 {
		return "", PolicyDown
	}
	a.boots.Add(1)
	return "worker-intro-" + b.ID, nil
}
func (a *workerFixtureAuthority) RecoverWorker(_ context.Context, w WorkerPrincipal, b WorkerBinding) (RecoveryEvidence, error) {
	switch a.expiredProof.Load() {
	case 1:
		return RecoveryEvidence{"SAFE", "safe-" + b.ID}, nil
	case 2:
		return RecoveryEvidence{"UNKNOWN", "unknown-" + b.ID}, nil
	case 3:
		return RecoveryEvidence{}, PolicyDown
	default:
		return RecoveryEvidence{"WAIT", ""}, nil
	}
}

func (a *workerFixtureAuthority) VerifyWorkerResult(_ context.Context, w WorkerPrincipal, b WorkerBinding, r Result) (ResultEvidence, error) {
	if b.Worker != w.Worker || b.Epoch != r.Epoch {
		return ResultEvidence{}, Forbidden
	}
	if a.expiredProof.Load() == 2 {
		return ResultEvidence{}, nil
	}
	return ResultEvidence{true, "verified-" + b.ID, r.Outcome, r.Artifacts, r.Failure}, nil
}
func (a *workerFixtureAuthority) AuthorizeWorkerArtifacts(context.Context, WorkerPrincipal, WorkerTaskScope, []Ref) error {
	if a.denied.Load() {
		return Forbidden
	}
	return nil
}

var wp = WorkerPrincipal{"tenant", "test", "main", "worker-one"}

type workerTestAuth struct{}

func (workerTestAuth) AuthenticateWorker(_ context.Context, c Credentials) (WorkerPrincipal, error) {
	if c.Audience != "workerRuntime" || c.Bearer != "worker-test" || c.Delegation != "" {
		return WorkerPrincipal{}, Unauthorized
	}
	return wp, nil
}
func (workerTestAuth) AuthenticateRecovery(_ context.Context, c Credentials) (RecoveryPrincipal, error) {
	if c.Bearer == "gateway-worker" && (c.Audience == "taskRecovery" || (c.Audience == "runtimeRead" && c.RuntimePhase == "EXECUTE")) {
		return RecoveryPrincipal{Worker: &wp}, nil
	}
	if c.Bearer == "coordinator-test" && c.Audience == "runtimeRead" && c.RuntimePhase == "CONFIRM" {
		return RecoveryPrincipal{Local: &principal}, nil
	}
	return RecoveryPrincipal{}, Unauthorized
}

type runtimePolicyFunc func(context.Context, WorkerPrincipal, WorkerTaskScope, RuntimeAuthorizationInput, []Selection) (RuntimeAuthorizationDecision, error)

func (f runtimePolicyFunc) AuthorizeRuntime(ctx context.Context, w WorkerPrincipal, s WorkerTaskScope, in RuntimeAuthorizationInput, sel []Selection) (RuntimeAuthorizationDecision, error) {
	return f(ctx, w, s, in, sel)
}

func TestPostgresRuntimeAuthorization(t *testing.T) {
	ctx, owner, db, _ := fixture(t, true, true)
	var role string
	if e := db.QueryRowContext(ctx, "SELECT current_user").Scan(&role); e != nil {
		t.Fatal(e)
	}
	for _, file := range []string{"004_worker_claims.sql", "grant_worker_runtime.sql"} {
		raw, e := os.ReadFile("../../schema/" + file)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = owner.ExecContext(ctx, strings.ReplaceAll(string(raw), `:"runtime_role"`, pgx.Identifier{role}.Sanitize())); e != nil {
			t.Fatal(e)
		}
	}
	a := &testAuthority{}
	wa := &workerFixtureAuthority{}
	s, e := NewWithResults(db, a, time.Minute, &testLeaseAuthority{}, time.Minute, &testResults{})
	if e != nil {
		t.Fatal(e)
	}
	worker, e := NewWorkerServiceWithResults(s, wa, time.Minute, wa)
	if e != nil {
		t.Fatal(e)
	}
	in := testInput()
	in.Mode = "BACKGROUND"
	preview, e := s.Preview(ctx, principal, in)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Start(ctx, principal, "runtime-policy-create", Submit{in, preview.Digest}); e != nil {
		t.Fatal(e)
	}
	pull, e := worker.Pull(ctx, wp, "runtime-policy-claim")
	if e != nil || pull.Claim == nil {
		t.Fatal(pull, e)
	}
	c := pull.Claim
	input := RuntimeAuthorizationInput{Tenant: wp.Tenant, Environment: wp.Environment, Lane: wp.Lane, Worker: wp.Worker, Proof: "holder-proof", Employee: principal.Employee, Task: c.Task, Attempt: c.Attempt, Claim: c.ID, Epoch: c.Epoch, Config: *pull.Config, Kind: "MCP_GATEWAY", Resources: []string{"mcp"}, Audience: "tools", Credential: "credential", Delegation: "runtime-delegation", ExpectedPolicy: "revision-a"}
	var calls atomic.Int32
	var revision atomic.Value
	revision.Store("revision-a")
	var down atomic.Bool
	policy := runtimePolicyFunc(func(ctx context.Context, w WorkerPrincipal, scope WorkerTaskScope, q RuntimeAuthorizationInput, sel []Selection) (RuntimeAuthorizationDecision, error) {
		calls.Add(1)
		if c := RuntimeAuthorizationCorrelation(ctx); c.RequestID != "runtime-check-001" || c.Traceparent != "00-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-bbbbbbbbbbbbbbbb-01" {
			return RuntimeAuthorizationDecision{}, PolicyDown
		}
		if down.Load() {
			return RuntimeAuthorizationDecision{}, errors.New("private source failure")
		}
		if w != wp || scope.Owner.Employee != principal.Employee || scope.Config.Ref != input.Config || len(sel) != 1 || sel[0].Resource != ref("mcp") || len(sel[0].Tools) != 1 || sel[0].Tools[0] != "read" {
			return RuntimeAuthorizationDecision{}, PolicyDown
		}
		return RuntimeAuthorizationDecision{"decision-a", revision.Load().(string)}, nil
	})
	cert, pool, proof := workerRuntimeTestCertificate(t)
	m := http.NewServeMux()
	if e = worker.MountRuntimeAuthorization(m, proof, policy); e != nil {
		t.Fatal(e)
	}
	server := httptest.NewUnstartedServer(m)
	server.TLS = &tls.Config{ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool, MinVersion: tls.VersionTLS13}
	server.StartTLS()
	defer server.Close()
	client := server.Client()
	client.Transport.(*http.Transport).TLSClientConfig.Certificates = []tls.Certificate{cert}
	request := func(q RuntimeAuthorizationInput, code Fault, expectedCalls int32) {
		t.Helper()
		before := calls.Load()
		raw, _ := json.Marshal(q)
		r, _ := http.NewRequest("POST", server.URL+"/internal/v1/worker-runtime-authorizations", strings.NewReader(string(raw)))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Request-ID", "runtime-check-001")
		r.Header.Set("traceparent", "00-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-bbbbbbbbbbbbbbbb-01")
		response, e := client.Do(r)
		if e != nil {
			t.Fatal(e)
		}
		defer response.Body.Close()
		if response.Header.Get("Cache-Control") != "no-store" || response.Header.Get("X-Request-ID") != "runtime-check-001" {
			t.Fatal("missing receipt headers")
		}
		if code != 0 {
			checkWorkerRuntimeError(t, response, code)
		} else {
			var result struct {
				Code int                        `json:"code"`
				Data RuntimeAuthorizationResult `json:"data"`
			}
			if e = json.NewDecoder(response.Body).Decode(&result); e != nil || response.StatusCode != 200 || result.Code != 0 || result.Data.Authorization != "decision-a" || result.Data.Policy != q.ExpectedPolicy || digest(result.Data.Request) != digest(q) {
				t.Fatal(response.StatusCode, result, e)
			}
		}
		if calls.Load()-before != expectedCalls {
			t.Fatal("unexpected policy call count")
		}
	}
	request(input, 0, 1)
	bad := input
	bad.Resources = []string{"absent"}
	request(bad, Forbidden, 0)
	bad = input
	bad.Employee = "other"
	request(bad, Conflict, 0)
	bad = input
	bad.Epoch++
	request(bad, Conflict, 0)
	bad = input
	bad.Delegation = c.Delegation
	request(bad, Conflict, 0)
	revision.Store("revision-b")
	request(input, Forbidden, 1)
	revision.Store("revision-a")
	down.Store(true)
	request(input, PolicyDown, 1)
	down.Store(false)
	wa.revoked.Store(true)
	request(input, Forbidden, 0)
	wa.revoked.Store(false)
	a.stale.Store(true)
	request(input, Conflict, 0)
	a.stale.Store(false)
	_, e = worker.CheckRuntimeAuthorization(ctx, input, nil)
	expectErr(t, e, PolicyDown)
	if _, e = owner.ExecContext(ctx, "UPDATE task_runtime.claims SET retired_at=clock_timestamp() WHERE id=$1", c.ID); e != nil {
		t.Fatal(e)
	}
	request(input, Conflict, 0)
	// The same attestation without verified TLS never reaches the policy source.
	raw, _ := json.Marshal(input)
	r := httptest.NewRequest("POST", "/internal/v1/worker-runtime-authorizations", strings.NewReader(string(raw)))
	r.Header.Set("X-Request-ID", "runtime-check-002")
	r.Header.Set("X-Forwarded-Client-Cert", proof)
	rec := httptest.NewRecorder()
	m.ServeHTTP(rec, r)
	checkWorkerRuntimeError(t, rec.Result(), Forbidden)
}

func TestPostgresWorkerClaims(t *testing.T) {
	ctx, owner, db1, db2 := fixture(t, true, true)
	var role string
	if e := db1.QueryRowContext(ctx, "SELECT current_user").Scan(&role); e != nil {
		t.Fatal(e)
	}
	migration, e := os.ReadFile("../../schema/004_worker_claims.sql")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = owner.ExecContext(ctx, string(migration)); e != nil {
		t.Fatal(e)
	}
	grant, e := os.ReadFile("../../schema/grant_worker_runtime.sql")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = owner.ExecContext(ctx, strings.ReplaceAll(string(grant), `:"runtime_role"`, pgx.Identifier{role}.Sanitize())); e != nil {
		t.Fatal(e)
	}
	a := &testAuthority{}
	l := &testLeaseAuthority{}
	ra := &testResults{}
	s, _ := NewWithResults(db1, a, time.Minute, l, time.Minute, ra)
	other, _ := NewWithResults(db2, a, time.Minute, l, time.Minute, ra)
	wa := &workerFixtureAuthority{}
	worker, _ := NewWorkerServiceWithResults(s, wa, time.Second, wa)
	worker2, _ := NewWorkerServiceWithResults(other, wa, time.Second, wa)
	w2 := wp
	w2.Worker = "worker-two"
	accept := func(p Principal, key, mode string) Task {
		t.Helper()
		in := testInput()
		in.Mode = mode
		v, e := s.Preview(ctx, p, in)
		if e != nil {
			t.Fatal(e)
		}
		r, e := s.Start(ctx, p, key, Submit{in, v.Digest})
		if e != nil {
			t.Fatal(e)
		}
		task, e := s.GetTask(ctx, p, r.Task)
		if e != nil {
			t.Fatal(e)
		}
		return task
	}
	count := func(table string, want int) {
		t.Helper()
		var n int
		if e := owner.QueryRowContext(ctx, "SELECT count(*) FROM task_runtime."+table).Scan(&n); e != nil || n != want {
			t.Fatalf("%s: %d want %d %v", table, n, want, e)
		}
	}
	local := accept(principal, "local-create-00001", "LOCAL")
	empty, e := worker.Pull(ctx, wp, "empty-poll-key-001")
	if e != nil || empty.Claim != nil || empty.Input != nil || empty.Config != nil {
		t.Fatal(empty, e)
	}
	count("claims", 0)
	count("worker_commands", 1)
	// Worker cannot receive another lane/tenant or turn a LOCAL task into a job.
	remote := principal
	remote.Lane = "other-lane"
	_ = accept(remote, "other-lane-create1", "BACKGROUND")
	remote = principal
	remote.Tenant = "other-tenant"
	_ = accept(remote, "other-tenant-create", "BACKGROUND")
	employee := principal
	employee.Employee = "worker-employee"
	job := accept(employee, "background-create1", "BACKGROUND")
	replay, e := worker2.Pull(ctx, wp, "empty-poll-key-001")
	if e != nil || replay.Claim != nil {
		t.Fatal(replay, e)
	}
	wa.down.Store(true)
	_, e = worker.Pull(ctx, wp, "unavailable-poll01")
	expectErr(t, e, PolicyDown)
	count("worker_commands", 1)
	wa.down.Store(false)
	wa.noCapacity.Store(true)
	p, e := worker.Pull(ctx, wp, "capacity-poll-0001")
	if e != nil || p.Claim != nil {
		t.Fatal(p, e)
	}
	wa.noCapacity.Store(false)
	type reply struct {
		r WorkerPull
		e error
	}
	ch := make(chan reply, 2)
	for _, svc := range []*WorkerService{worker, worker2} {
		go func(svc *WorkerService) { r, e := svc.Pull(ctx, wp, "same-worker-poll01"); ch <- reply{r, e} }(svc)
	}
	x, y := <-ch, <-ch
	if x.e != nil || y.e != nil || x.r.Claim == nil || y.r.Claim == nil || digest(x.r) != digest(y.r) || x.r.Claim.Task != job.ID || x.r.Claim.Epoch != 1 || x.r.Config == nil || *x.r.Config != job.Config || wa.boots.Load() != 1 {
		t.Fatal(x, y)
	}
	c := *x.r.Claim
	count("claims", 1)
	b, cfg, e := worker.ReadBinding(ctx, wp, c.Task, c.Attempt, c.ID, c.Epoch)
	if e != nil || b.Employee != employee.Employee || b.Worker != wp.Worker || cfg.Ref != job.Config {
		t.Fatal(b, cfg, e)
	}
	_, e = worker2.Read(ctx, w2, c.Task, c.ID)
	expectErr(t, e, NotFound)
	_, _, e = worker.ReadBinding(ctx, wp, c.Task, c.Attempt, c.ID, 2)
	expectErr(t, e, Conflict)
	_, e = s.GetLocalClaim(ctx, employee, c.Task, c.ID)
	expectErr(t, e, Conflict)
	snap, e := s.GetTask(ctx, principal, local.ID)
	if e != nil || snap.Stage != "ACCEPTED" {
		t.Fatal(snap, e)
	}
	wa.revoked.Store(true)
	_, e = worker.Pull(ctx, wp, "same-worker-poll01")
	expectErr(t, e, Forbidden)
	wa.revoked.Store(false)
	renewed, e := worker.Renew(ctx, wp, "same-renew-key-001", c.Task, c.ID, 1)
	if e != nil {
		t.Fatal(renewed, e)
	}
	again, e := worker2.Renew(ctx, wp, "same-renew-key-001", c.Task, c.ID, 1)
	if e != nil || digest(again) != digest(renewed) {
		t.Fatal(again, e)
	}
	_, e = worker.Renew(ctx, wp, "same-renew-key-001", c.Task, c.ID, 2)
	expectErr(t, e, KeyConflict)
	waitAfter(t, ctx, renewed.Expires)
	_, e = worker.Read(ctx, wp, c.Task, c.ID)
	expectErr(t, e, Conflict)
	_, e = worker.Renew(ctx, wp, "expired-renew-0001", c.Task, c.ID, 1)
	expectErr(t, e, Conflict)
	p, e = worker2.Pull(ctx, w2, "no-proof-poll-0001")
	if e != nil || p.Claim != nil {
		t.Fatal(p, e)
	}
	count("claims", 1)
	wa.expiredProof.Store(3)
	_, e = worker2.Pull(ctx, w2, "proof-source-down1")
	expectErr(t, e, PolicyDown)
	count("claims", 1)
	wa.expiredProof.Store(1)
	p, e = worker2.Pull(ctx, w2, "recover-poll-0001")
	if e != nil || p.Claim == nil || p.Claim.Task != job.ID || p.Claim.Epoch != 2 {
		t.Fatal(p, e)
	}
	next := *p.Claim
	_, e = worker.Read(ctx, wp, c.Task, c.ID)
	expectErr(t, e, Conflict)
	_, e = worker2.Read(ctx, w2, next.Task, next.ID)
	if e != nil {
		t.Fatal(e)
	}
	waitAfter(t, ctx, next.Expires)
	wa.expiredProof.Store(2)
	p, e = worker.Pull(ctx, wp, "unknown-poll-0001")
	if e != nil || p.Claim != nil {
		t.Fatal(p, e)
	}
	snap, e = s.GetTask(ctx, employee, job.ID)
	if e != nil || snap.Status != "RECONCILING" || snap.Sequence != 1 {
		t.Fatal(snap, e)
	}
	count("worker_recovery_holds", 1)
	count("claims", 2)
	var retired bool
	if e = owner.QueryRowContext(ctx, `SELECT retired_at IS NOT NULL FROM task_runtime.claims WHERE id=$1`, next.ID).Scan(&retired); e != nil || retired {
		t.Fatal(retired, e)
	}
	// Distinct worker instances compete for one explicitly BACKGROUND task.
	job2 := accept(principal, "competition-create1", "BACKGROUND")
	for i, svc := range []*WorkerService{worker, worker2} {
		go func(i int, svc *WorkerService) {
			w := []WorkerPrincipal{wp, w2}[i]
			r, e := svc.Pull(ctx, w, "competition-poll01")
			ch <- reply{r, e}
		}(i, svc)
	}
	x, y = <-ch, <-ch
	if x.e != nil || y.e != nil || (x.r.Claim == nil) == (y.r.Claim == nil) {
		t.Fatal(x, y)
	}
	var won WorkerPull
	if x.r.Claim != nil {
		won = x.r
	} else {
		won = y.r
	}
	if won.Claim.Task != job2.ID {
		t.Fatal(won)
	}
	count("claims", 3)
	// Failure at commit rolls back lease, poll receipt, stage and audit together.
	job3 := accept(principal, "rollback-create-001", "BACKGROUND")
	if _, e = owner.ExecContext(ctx, `CREATE FUNCTION task_runtime.fail_worker_commit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'injected worker commit failure'; END $$; CREATE CONSTRAINT TRIGGER fail_worker_commit AFTER INSERT ON task_runtime.worker_audit_outbox DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION task_runtime.fail_worker_commit()`); e != nil {
		t.Fatal(e)
	}
	_, e = worker.Pull(ctx, wp, "rollback-poll-0001")
	expectErr(t, e, Unknown)
	count("claims", 3)
	snap, e = s.GetTask(ctx, principal, job3.ID)
	if e != nil || snap.Stage != "ACCEPTED" {
		t.Fatal(snap, e)
	}
	if _, e = owner.ExecContext(ctx, "DROP TRIGGER fail_worker_commit ON task_runtime.worker_audit_outbox"); e != nil {
		t.Fatal(e)
	}
	p, e = worker.Pull(ctx, wp, "rollback-poll-0001")
	if e != nil || p.Claim == nil || p.Claim.Task != job3.ID {
		t.Fatal(p, e)
	}
	// Separate workload route and shared recovery audience, no auth fallback.
	mux := http.NewServeMux()
	if e = s.MountWithWorker(mux, leaseAuthenticator{}, worker, workerTestAuth{}, workerTestAuth{}); e != nil {
		t.Fatal(e)
	}
	call := func(method, path, body, key, token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Idempotency-Key", key)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	w := call("POST", "/internal/v1/worker-claims", "{}", "rollback-poll-0001", "desktop-test")
	if w.Code != 401 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call("POST", "/internal/v1/worker-claims", "{}", "rollback-poll-0001", "worker-test")
	var env struct {
		Data WorkerPull `json:"data"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &env) != nil || digest(env.Data) != digest(p) {
		t.Fatal(w.Code, w.Body.String())
	}
	base := "/internal/v1/worker-tasks/" + p.Claim.Task + "/claims/" + p.Claim.ID
	w = call("GET", base, "", "", "worker-test")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call("POST", base+"/renewals", `{"epoch":1}`, "http-renew-worker1", "worker-test")
	var renewal struct {
		Data WorkerRenewal `json:"data"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &renewal) != nil || renewal.Data.NextAction != "CONTINUE" {
		t.Fatal(w.Code, w.Body.String())
	}
	bindPath := "/internal/v1/tasks/" + p.Claim.Task + "/attempts/" + p.Claim.Attempt + "/execution-binding?claim_id=" + p.Claim.ID + "&epoch=1"
	w = call("GET", bindPath, "", "", "worker-test")
	if w.Code != 401 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call("GET", bindPath, "", "", "gateway-worker")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"worker_ref":"worker-one"`) || strings.Contains(w.Body.String(), `"device_ref"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	configPath := "/internal/v1/runtime-configs/" + p.Config.ID + "/versions/" + p.Config.Version + "?digest=" + p.Config.Digest + "&phase=EXECUTE&task_id=" + p.Claim.Task + "&attempt_id=" + p.Claim.Attempt + "&claim_id=" + p.Claim.ID + "&epoch=1"
	w = call("GET", configPath, "", "", "gateway-worker")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call("GET", configPath, "", "", "coordinator-test")
	if w.Code != 401 {
		t.Fatal(w.Code, w.Body.String())
	}
	// Worker events and terminal results use actual workload identity; cancellation
	// blocks subsequent execution but can still accept a trusted current result.
	wa.expiredProof.Store(1)
	ev := ClaimEvent{"worker-start", p.Claim.Epoch, 1, "STARTED", "started"}
	_, e = worker.RecordEvent(ctx, w2, "wrong-worker-event1", p.Claim.Task, p.Claim.ID, ev)
	expectErr(t, e, NotFound)
	w = call("POST", base+"/events", encode(map[string]any{"event": ev}), "http-worker-event1", "worker-test")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	v, e := worker2.RecordEvent(ctx, wp, "duplicate-worker-01", p.Claim.Task, p.Claim.ID, ev)
	if e != nil || v.Sequence != 1 || v.Status != "RUNNING" {
		t.Fatal(v, e)
	}
	v, e = s.Cancel(ctx, principal, "worker-cancel-0001", p.Claim.Task, "cancel")
	if e != nil || v.Status != "CANCEL_REQUESTED" {
		t.Fatal(v, e)
	}
	_, _, e = worker.ReadBinding(ctx, wp, p.Claim.Task, p.Claim.Attempt, p.Claim.ID, p.Claim.Epoch)
	expectErr(t, e, Conflict)
	for _, key := range []string{"http-renew-worker1", "http-stop-worker01", "http-stop-worker01"} {
		w = call("POST", base+"/renewals", `{"epoch":1}`, key, "worker-test")
		var stop struct {
			Data WorkerRenewal `json:"data"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &stop) != nil || stop.Data.NextAction != "CANCEL" ||
			!stop.Data.Expires.Equal(renewal.Data.Expires) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	result := Result{Epoch: p.Claim.Epoch, Outcome: "SUCCEEDED", Artifacts: []Ref{ref("worker-artifact")}}
	w = call("POST", base+"/results", encode(result), "http-worker-result1", "worker-test")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	v, e = worker2.Complete(ctx, wp, "http-worker-result1", p.Claim.Task, p.Claim.ID, result)
	if e != nil || v.Status != "SUCCEEDED" || len(v.Artifacts) != 1 || v.Sequence != 3 {
		t.Fatal(v, e)
	}
	snap, e = s.GetTask(ctx, principal, p.Claim.Task)
	if e != nil || snap.Status != "SUCCEEDED" || snap.Artifacts[0] != result.Artifacts[0] {
		t.Fatal(snap, e)
	}
	_, e = worker.RecordEvent(ctx, wp, "terminal-worker-ev1", p.Claim.Task, p.Claim.ID, ClaimEvent{"later", 1, 2, "PROGRESS", "late"})
	expectErr(t, e, Conflict)
	wa.expiredProof.Store(0)
	unknownJob := accept(principal, "worker-unknown-create", "BACKGROUND")
	p, e = worker.Pull(ctx, wp, "worker-unknown-poll1")
	if e != nil || p.Claim == nil || p.Claim.Task != unknownJob.ID {
		t.Fatal(p, e)
	}
	wa.expiredProof.Store(2)
	v, e = worker.Complete(ctx, wp, "worker-unknown-result", p.Claim.Task, p.Claim.ID, Result{Epoch: p.Claim.Epoch, Outcome: "CANCELLED", Artifacts: []Ref{}})
	if e != nil || v.Status != "RECONCILING" {
		t.Fatal(v, e)
	}
	if e = owner.QueryRowContext(ctx, `SELECT retired_at IS NOT NULL FROM task_runtime.claims WHERE id=$1`, p.Claim.ID).Scan(&retired); e != nil || retired {
		t.Fatal(retired, e)
	}
	wa.expiredProof.Store(0)
	cancelRace := accept(principal, "worker-race-create1", "BACKGROUND")
	go func() { r, e := worker2.Pull(ctx, w2, "worker-race-poll01"); ch <- reply{r, e} }()
	v, e = s.Cancel(ctx, principal, "worker-race-cancel1", cancelRace.ID, "cancel race")
	x = <-ch
	if e != nil || x.e != nil {
		t.Fatal(v, e, x)
	}
	if v.Status == "CANCELLED" {
		if x.r.Claim != nil {
			t.Fatal(x, v)
		}
	} else if v.Status != "CANCEL_REQUESTED" || x.r.Claim == nil || x.r.Claim.Task != cancelRace.ID {
		t.Fatal(x, v)
	}
	var n int
	if e = db1.QueryRowContext(ctx, `SELECT count(*) FROM task_runtime.worker_commands`).Scan(&n); e != nil || n != 0 {
		t.Fatal("RLS", n, e)
	}
}
