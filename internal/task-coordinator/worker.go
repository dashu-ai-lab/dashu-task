package taskcoordinator

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// WorkerPrincipal is a verified workload, never an employee or a desktop
// principal. Employee scope is read from the selected persisted task.
type WorkerPrincipal struct{ Tenant, Environment, Lane, Worker string }

func (w WorkerPrincipal) valid() bool {
	return id(w.Tenant) && id(w.Environment) && id(w.Lane) && id(w.Worker)
}

type WorkerBinding struct {
	Claim
	Mode        string  `json:"execution_mode"`
	Worker      string  `json:"worker_ref"`
	Config      Ref     `json:"effective_runtime_config_ref"`
	Tenant      string  `json:"tenant_ref"`
	Employee    string  `json:"employee_id"`
	Project     *string `json:"project_ref"`
	Environment string  `json:"environment_ref"`
	Lane        string  `json:"lane_key"`
}
type WorkerPull struct {
	Claim  *Claim `json:"claim"`
	Input  *Input `json:"input"`
	Config *Ref   `json:"effective_runtime_config_ref"`
}
type RecoveryEvidence struct{ State, Reference string }

// Owner identifies persisted attribution; it is not an authenticated holder.
type WorkerTaskScope struct {
	Owner             Principal
	TaskID, AttemptID string
	Input             Input
	Config            Config
}

// All checks are live. Permit checks the named workload AND current employee,
// exact resources, material, bindings, execution mode and capability. False is
// a known denial; an unavailable authority must return an error. Capacity is
// checked only on a fresh poll. Bootstrap proposals are inert until committed
// binding readback. Recover must independently prove permanent old-epoch
// fencing and safe resumption (SAFE), or known uncertain physical effects
// (UNKNOWN). A temporarily ineligible candidate may return WAIT; no timeout
// alone can produce SAFE. Adapters must not call back into a locked task row.
type WorkerAuthority interface {
	AuthorizeWorker(context.Context, WorkerPrincipal, string) error
	Capacity(context.Context, WorkerPrincipal) (bool, error)
	Permit(context.Context, WorkerPrincipal, WorkerTaskScope, string) (bool, error)
	BootstrapWorker(context.Context, WorkerPrincipal, WorkerBinding) (string, error)
	RecoverWorker(context.Context, WorkerPrincipal, WorkerBinding) (RecoveryEvidence, error)
}

// RuntimeAuthorizationInput is an identity-service attestation, not a Worker
// bearer or a self-reported employee principal. The task row remains authoritative.
type RuntimeAuthorizationInput struct {
	Tenant         string   `json:"tenant_ref"`
	Environment    string   `json:"environment_ref"`
	Lane           string   `json:"lane_key"`
	Worker         string   `json:"worker_ref"`
	Proof          string   `json:"holder_proof_ref"`
	Employee       string   `json:"employee_id"`
	Project        *string  `json:"project_ref"`
	Task           string   `json:"task_id"`
	Attempt        string   `json:"attempt_id"`
	Claim          string   `json:"claim_id"`
	Epoch          int64    `json:"epoch"`
	Config         Ref      `json:"effective_runtime_config_ref"`
	Kind           string   `json:"target_kind"`
	Resources      []string `json:"resource_ids"`
	Audience       string   `json:"audience"`
	Credential     string   `json:"credential_id"`
	Delegation     string   `json:"delegation_ref"`
	ExpectedPolicy string   `json:"expected_policy_revision"`
	Phase          string   `json:"phase,omitempty"`
}

// 旧网关报文无 phase。签发前没有委托或凭据，首次兑换也没有原凭据。
func (in RuntimeAuthorizationInput) validPhase() bool {
	switch in.Phase {
	case "":
		return id(in.Credential) && id(in.Delegation) && id(in.ExpectedPolicy)
	case "ISSUE":
		return in.Credential == "" && in.Delegation == "" && in.ExpectedPolicy == ""
	case "EXCHANGE":
		return in.Credential == "" && id(in.Delegation) && id(in.ExpectedPolicy)
	case "RENEW":
		return id(in.Credential) && id(in.Delegation) && id(in.ExpectedPolicy)
	default:
		return false
	}
}

func (in RuntimeAuthorizationInput) valid() bool {
	for _, v := range []string{in.Tenant, in.Environment, in.Lane, in.Worker, in.Proof, in.Employee, in.Task, in.Attempt, in.Claim, in.Audience} {
		if !id(v) {
			return false
		}
	}
	if !in.validPhase() || in.Project != nil && !id(*in.Project) || in.Epoch < 1 || in.Epoch > maxEpoch ||
		!in.Config.valid() || in.Resources == nil || (in.Phase != "" && in.Kind != "MODEL_GATEWAY") {
		return false
	}
	if in.Kind == "MODEL_GATEWAY" {
		return len(in.Resources) == 0
	}
	if in.Kind != "MCP_GATEWAY" || len(in.Resources) == 0 || len(in.Resources) > 100 {
		return false
	}
	seen := map[string]bool{}
	for _, r := range in.Resources {
		if !id(r) || seen[r] {
			return false
		}
		seen[r] = true
	}
	return true
}

// RuntimeAuthorizationSource must evaluate the exact current workload, employee,
// project, configuration, audience and selected resources/tools in one policy
// decision. The revision and reference come from that authority, not a hash of
// the request, a boolean Permit, or the credential's expected revision.
type RuntimeAuthorizationSource interface {
	AuthorizeRuntime(context.Context, WorkerPrincipal, WorkerTaskScope, RuntimeAuthorizationInput, []Selection) (RuntimeAuthorizationDecision, error)
}
type RuntimeAuthorizationDecision struct {
	Authorization string `json:"authorization_ref"`
	Policy        string `json:"policy_revision"`
}
type RuntimeAuthorizationResult struct {
	Request RuntimeAuthorizationInput `json:"request"`
	RuntimeAuthorizationDecision
}

func runtimeSelections(c Config, in RuntimeAuthorizationInput) ([]Selection, error) {
	if c.Ref != in.Config {
		return nil, Conflict
	}
	if in.Kind == "MODEL_GATEWAY" {
		if !c.Model.valid() {
			return nil, PolicyDown
		}
		return []Selection{{Kind: "MODEL", Resource: c.Model, Tools: []string{}}}, nil
	}
	out := make([]Selection, 0, len(in.Resources))
	for _, r := range in.Resources {
		found := false
		for _, s := range c.Resources {
			if s.Kind == "MCP" && s.Resource.ID == r && s.Resource.valid() && len(s.Tools) > 0 {
				if found {
					return nil, PolicyDown
				}
				found = true
				s.Tools = append([]string(nil), s.Tools...)
				out = append(out, s)
			}
		}
		if !found {
			return nil, Forbidden
		}
	}
	return out, nil
}

// CheckRuntimeAuthorization reads the live claim under the task owner's lock.
// No quota hold or physical-call permission is created here. The source must
// never call back into the locked task row.
func (s *WorkerService) CheckRuntimeAuthorization(ctx context.Context, in RuntimeAuthorizationInput, source RuntimeAuthorizationSource) (RuntimeAuthorizationResult, error) {
	bad := RuntimeAuthorizationResult{}
	if !in.valid() {
		return bad, Invalid
	}
	if s == nil || s.task == nil || s.auth == nil || source == nil {
		return bad, PolicyDown
	}
	const action = "runtime.target.authorize"
	w := WorkerPrincipal{in.Tenant, in.Environment, in.Lane, in.Worker}
	if e := s.authorize(ctx, w, action); e != nil {
		return bad, e
	}
	t, e := s.task.begin(ctx, workerScope(w))
	if e != nil {
		return bad, e
	}
	defer t.Rollback()
	p, v, c, e := s.current(ctx, t, w, in.Task, in.Claim, action)
	if e != nil {
		return bad, e
	}
	if v.attempt != in.Attempt || c.Epoch != in.Epoch || v.config.Ref != in.Config || c.Delegation == in.Delegation || p.Employee != in.Employee || (in.Project == nil && v.input.Project != "") || (in.Project != nil && *in.Project != v.input.Project) {
		return bad, Conflict
	}
	selected, e := runtimeSelections(v.config, in)
	if e != nil {
		return bad, e
	}
	ctx, cancel := context.WithDeadline(ctx, c.Expires)
	defer cancel()
	if e = authorityError(s.task.authority.Confirm(ctx, p, v.config)); e != nil {
		return bad, e
	}
	// Keep the echoed request independent from source-owned slices and pointers.
	policyInput := in
	policyInput.Resources = append([]string{}, in.Resources...)
	if in.Project != nil {
		value := *in.Project
		policyInput.Project = &value
	}
	d, e := source.AuthorizeRuntime(ctx, w, WorkerTaskScope{p, v.taskID, v.attempt, v.input, v.config}, policyInput, selected)
	if e != nil {
		return bad, authorityError(e)
	}
	if !id(d.Authorization) || !id(d.Policy) {
		return bad, PolicyDown
	}
	if in.Phase != "ISSUE" && d.Policy != in.ExpectedPolicy {
		return bad, Forbidden
	}
	if e = s.authorize(ctx, w, action); e != nil {
		return bad, e
	}
	now, e := clock(ctx, t)
	if e != nil {
		return bad, e
	}
	if ctx.Err() != nil || !now.Before(c.Expires) {
		return bad, Conflict
	}
	return RuntimeAuthorizationResult{in, d}, nil
}

// WorkerService shares the task owner's database/row lock but never fabricates
// an employee authentication. It does not execute a model or tool.
type WorkerService struct {
	task    *Service
	auth    WorkerAuthority
	ttl     time.Duration
	results WorkerResultAuthority
}

func NewWorkerService(s *Service, a WorkerAuthority, ttl time.Duration) (*WorkerService, error) {
	if s == nil || a == nil || s.results == nil || ttl <= 0 || ttl > 15*time.Minute {
		return nil, Invalid
	}
	return &WorkerService{task: s, auth: a, ttl: ttl}, nil
}
func (s *WorkerService) authorize(ctx context.Context, w WorkerPrincipal, action string) error {
	if !w.valid() {
		return Unauthorized
	}
	return authorityError(s.auth.AuthorizeWorker(ctx, w, action))
}
func workerScope(w WorkerPrincipal) Principal {
	return Principal{Tenant: w.Tenant, Environment: w.Environment, Lane: w.Lane}
}
func workerLock(ctx context.Context, t *sql.Tx, w WorkerPrincipal, action, key string) error {
	if _, e := t.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, digest([]string{w.Tenant, w.Environment, w.Worker, action, key})); e != nil {
		return Internal
	}
	return nil
}
func workerBinding(w WorkerPrincipal, p Principal, v lockedTask, c Claim) WorkerBinding {
	return WorkerBinding{Claim: c, Mode: "BACKGROUND", Worker: w.Worker, Config: v.config.Ref, Tenant: w.Tenant, Employee: p.Employee, Project: project(v.input.Project), Environment: w.Environment, Lane: w.Lane}
}
func workerMatch(w WorkerPrincipal, v lockedTask, c storedClaim) bool {
	return v.input.Mode == "BACKGROUND" && v.lane == w.Lane && c.mode == "BACKGROUND" && c.holder == w.Worker && c.lane == w.Lane && c.Task == v.taskID && c.Attempt == v.attempt && c.retired == nil && c.Epoch > 0 && id(c.Delegation)
}

// This owner scope is derived from stored task fields only, for database joins
// and policy input; it is not accepted as an authenticated request principal.
func (s *WorkerService) lockOwner(ctx context.Context, t *sql.Tx, w WorkerPrincipal, task, employee string) (Principal, lockedTask, error) {
	p := workerScope(w)
	p.Employee = employee
	var lane string
	e := t.QueryRowContext(ctx, `SELECT device,lane FROM task_runtime.tasks WHERE tenant=$1 AND environment=$2 AND employee=$3 AND id=$4 FOR UPDATE`, p.Tenant, p.Environment, p.Employee, task).Scan(&p.Device, &lane)
	if e != nil {
		return p, lockedTask{}, readError(e)
	}
	if lane != w.Lane || !p.valid() {
		return p, lockedTask{}, NotFound
	}
	v, e := s.task.lockOwnedTask(ctx, t, p, task)
	if e != nil {
		return p, v, e
	}
	if v.input.Mode != "BACKGROUND" {
		return p, v, NotFound
	}
	return p, v, nil
}

// HarnessWorkerCapabilities must resolve support from trusted deployment facts,
// not from caller headers or the claim request body.
type HarnessWorkerCapabilities interface {
	SupportsHarnessPlan(context.Context, WorkerPrincipal, Ref, int) (bool, error)
}

func (s *WorkerService) permit(ctx context.Context, w WorkerPrincipal, p Principal, v lockedTask, action string) error {
	if h := v.config.HarnessPlan; h != nil {
		capabilities, ok := s.auth.(HarnessWorkerCapabilities)
		if !ok {
			return Forbidden
		}
		allowed, err := capabilities.SupportsHarnessPlan(ctx, w, h.RuntimeProfile, h.SchemaVersion)
		if err != nil {
			return authorityError(err)
		}
		if !allowed {
			return Forbidden
		}
	}
	ok, e := s.auth.Permit(ctx, w, WorkerTaskScope{p, v.taskID, v.attempt, v.input, v.config}, action)
	if e != nil {
		return authorityError(e)
	}
	if !ok {
		return Forbidden
	}
	return nil
}
func writeWorkerReceipt(ctx context.Context, t *sql.Tx, w WorkerPrincipal, action, key, d string, p Principal, c *Claim, value any, now time.Time) error {
	var emp, task, attempt, claim, epoch any
	if c != nil {
		emp, task, attempt, claim, epoch = p.Employee, c.Task, c.Attempt, c.ID, c.Epoch
	}
	if _, e := t.ExecContext(ctx, `INSERT INTO task_runtime.worker_commands(tenant,environment,worker,lane,action,command_key,request_digest,employee,task_id,attempt_id,claim_id,epoch,receipt,created_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`, w.Tenant, w.Environment, w.Worker, w.Lane, action, key, d, emp, task, attempt, claim, epoch, encode(value), now); e != nil {
		return Internal
	}
	if _, e := t.ExecContext(ctx, `INSERT INTO task_runtime.worker_audit_outbox(tenant,environment,worker,action,command_key,created_at) VALUES($1,$2,$3,$4,$5,$6)`, w.Tenant, w.Environment, w.Worker, action, key, now); e != nil {
		return Internal
	}
	return nil
}

type workerReceipt struct {
	lane, digest                   string
	employee, task, attempt, claim *string
	epoch                          *int64
	raw                            []byte
}

func (s *WorkerService) replay(ctx context.Context, t *sql.Tx, w WorkerPrincipal, action, key, d string) (workerReceipt, bool, error) {
	var r workerReceipt
	e := t.QueryRowContext(ctx, `SELECT lane,request_digest,employee,task_id,attempt_id,claim_id,epoch,receipt FROM task_runtime.worker_commands WHERE tenant=$1 AND environment=$2 AND worker=$3 AND action=$4 AND command_key=$5`, w.Tenant, w.Environment, w.Worker, action, key).Scan(&r.lane, &r.digest, &r.employee, &r.task, &r.attempt, &r.claim, &r.epoch, &r.raw)
	if errors.Is(e, sql.ErrNoRows) {
		return r, false, nil
	}
	if e != nil {
		return r, false, Internal
	}
	if r.lane != w.Lane {
		return r, true, NotFound
	}
	if r.claim != nil {
		if r.employee == nil || r.task == nil || r.attempt == nil || r.epoch == nil {
			return r, true, Internal
		}
		p, v, e := s.lockOwner(ctx, t, w, *r.task, *r.employee)
		if e != nil {
			return r, true, e
		}
		if e = s.permit(ctx, w, p, v, action); e != nil {
			return r, true, e
		}
	}
	if e = s.authorize(ctx, w, action); e != nil {
		return r, true, e
	}
	if r.digest != d {
		return r, true, KeyConflict
	}
	return r, true, nil
}
func (r workerReceipt) matches(c *Claim) bool {
	if c == nil {
		return r.claim == nil
	}
	return r.claim != nil && r.task != nil && r.attempt != nil && r.epoch != nil && c.ID == *r.claim && c.Task == *r.task && c.Attempt == *r.attempt && c.Epoch == *r.epoch && id(c.Delegation)
}

type candidate struct{ task, employee string }

// Serializes polls in a tenant/environment/lane. Does not skip locked rows and
// confuse a busy database with a truly empty queue. Cancel/renew share task locks.
func (s *WorkerService) Pull(ctx context.Context, w WorkerPrincipal, key string) (WorkerPull, error) {
	const action = "worker.claim"
	if !keyPattern.MatchString(key) {
		return WorkerPull{}, Invalid
	}
	if e := s.authorize(ctx, w, action); e != nil {
		return WorkerPull{}, e
	}
	d := digest(struct{}{})
	t, e := s.task.begin(ctx, workerScope(w))
	if e != nil {
		return WorkerPull{}, e
	}
	defer t.Rollback()
	if e = workerLock(ctx, t, w, action, key); e != nil {
		return WorkerPull{}, e
	}
	if old, found, e := s.replay(ctx, t, w, action, key, d); found || e != nil {
		if e != nil {
			return WorkerPull{}, e
		}
		var r WorkerPull
		if json.Unmarshal(old.raw, &r) != nil || !old.matches(r.Claim) || (r.Claim == nil && (r.Input != nil || r.Config != nil)) || (r.Claim != nil && (r.Input == nil || r.Input.Mode != "BACKGROUND" || r.Config == nil || !r.Config.valid())) {
			return WorkerPull{}, Internal
		}
		return r, nil
	}
	if _, e = t.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, digest([]string{"worker-queue", w.Tenant, w.Environment, w.Lane})); e != nil {
		return WorkerPull{}, Internal
	}
	capacity, e := s.auth.Capacity(ctx, w)
	if e != nil {
		return WorkerPull{}, authorityError(e)
	}
	r := WorkerPull{}
	var owner Principal
	if capacity {
		rows, e := t.QueryContext(ctx, `SELECT id,employee FROM task_runtime.tasks x WHERE tenant=$1 AND environment=$2 AND lane=$3 AND input->>'execution_mode'='BACKGROUND' AND status IN ('QUEUED','RUNNING','RECOVERING') AND NOT EXISTS(SELECT 1 FROM task_runtime.claims c WHERE (c.tenant,c.environment,c.employee,c.task_id)=(x.tenant,x.environment,x.employee,x.id) AND c.retired_at IS NULL AND c.expires_at>clock_timestamp()) ORDER BY updated_at,id,employee LIMIT 1001`, w.Tenant, w.Environment, w.Lane)
		if e != nil {
			return r, Internal
		}
		var queue []candidate
		for rows.Next() {
			var v candidate
			if e = rows.Scan(&v.task, &v.employee); e != nil {
				rows.Close()
				return r, Internal
			}
			queue = append(queue, v)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return r, Internal
		}
		if len(queue) > 1000 {
			return r, PolicyDown
		}
		for _, v := range queue {
			p, task, e := s.lockOwner(ctx, t, w, v.task, v.employee)
			if e != nil {
				return r, e
			}
			if !liveTask(task) {
				continue
			}
			e = s.permit(ctx, w, p, task, action)
			if errors.Is(e, Forbidden) {
				continue
			}
			if e != nil {
				return r, e
			}
			c, ok, e := s.take(ctx, t, w, p, task)
			if e != nil {
				return r, e
			}
			if ok {
				owner = p
				r = WorkerPull{&c, &task.input, &task.config.Ref}
				break
			}
		}
	}
	if e = s.authorize(ctx, w, action); e != nil {
		return WorkerPull{}, e
	}
	now, e := clock(ctx, t)
	if e != nil {
		return WorkerPull{}, e
	}
	if r.Claim != nil && !now.Before(r.Claim.Expires) {
		return WorkerPull{}, Conflict
	}
	if e = writeWorkerReceipt(ctx, t, w, action, key, d, owner, r.Claim, r, now); e != nil {
		return WorkerPull{}, e
	}
	if e = commit(t); e != nil {
		return WorkerPull{}, e
	}
	return r, nil
}
func (s *WorkerService) take(ctx context.Context, t *sql.Tx, w WorkerPrincipal, p Principal, v lockedTask) (Claim, bool, error) {
	now, e := clock(ctx, t)
	if e != nil {
		return Claim{}, false, e
	}
	old, e := s.task.currentClaim(ctx, t, p, v.taskID)
	epoch := int64(1)
	var proof any
	if e == nil {
		if old.mode != "BACKGROUND" || old.lane != w.Lane || old.Attempt != v.attempt || old.Epoch == maxEpoch {
			return Claim{}, false, Conflict
		}
		if now.Before(old.Expires) {
			return Claim{}, false, nil
		}
		previous := w
		previous.Worker = old.holder
		decision, e := s.auth.RecoverWorker(ctx, w, workerBinding(previous, p, v, old.Claim))
		if e != nil {
			return Claim{}, false, authorityError(e)
		}
		switch decision.State {
		case "WAIT":
			if decision.Reference != "" {
				return Claim{}, false, PolicyDown
			}
			return Claim{}, false, nil
		case "UNKNOWN":
			if !id(decision.Reference) {
				return Claim{}, false, PolicyDown
			}
			now, e = clock(ctx, t)
			if e != nil {
				return Claim{}, false, e
			}
			seq, e := updateState(ctx, t, p, v, "RECONCILING", "RECONCILING", "RECONCILING", nil, nil, now)
			if e != nil {
				return Claim{}, false, e
			}
			if e = internalEvent(ctx, t, p, v, seq, "STATE_CHANGED", "旧领取外部副作用待核对", now); e != nil {
				return Claim{}, false, e
			}
			if _, e = t.ExecContext(ctx, `INSERT INTO task_runtime.worker_recovery_holds(tenant,environment,employee,task_id,attempt_id,claim_id,epoch,evidence_ref,detected_by,created_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, p.Tenant, p.Environment, p.Employee, v.taskID, v.attempt, old.ID, old.Epoch, decision.Reference, w.Worker, now); e != nil {
				return Claim{}, false, Internal
			}
			return Claim{}, false, nil
		case "SAFE":
			if !id(decision.Reference) {
				return Claim{}, false, PolicyDown
			}
			proof = decision.Reference
			epoch = old.Epoch + 1
		default:
			return Claim{}, false, PolicyDown
		}
	} else if !errors.Is(e, NotFound) {
		return Claim{}, false, e
	} else {
		if v.status != "QUEUED" {
			return Claim{}, false, Conflict
		}
		var ever bool
		if e = t.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM task_runtime.claims WHERE tenant=$1 AND environment=$2 AND employee=$3 AND task_id=$4)`, p.Tenant, p.Environment, p.Employee, v.taskID).Scan(&ever); e != nil {
			return Claim{}, false, Internal
		}
		if ever {
			return Claim{}, false, Conflict
		}
	}
	n, e := newID()
	if e != nil {
		return Claim{}, false, Internal
	}
	now, e = clock(ctx, t)
	if e != nil {
		return Claim{}, false, e
	}
	c := Claim{ID: n, Task: v.taskID, Attempt: v.attempt, Epoch: epoch, Expires: now.Add(s.ttl).Truncate(time.Microsecond)}
	c.Delegation, e = s.auth.BootstrapWorker(ctx, w, workerBinding(w, p, v, c))
	if e != nil {
		return Claim{}, false, authorityError(e)
	}
	if !id(c.Delegation) {
		return Claim{}, false, PolicyDown
	}
	if e = s.permit(ctx, w, p, v, "worker.claim"); e != nil {
		return Claim{}, false, e
	}
	issued, e := clock(ctx, t)
	if e != nil {
		return Claim{}, false, e
	}
	if !issued.Before(c.Expires) {
		return Claim{}, false, Conflict
	}
	if epoch > 1 {
		if _, e = t.ExecContext(ctx, `UPDATE task_runtime.claims SET retired_at=$1 WHERE tenant=$2 AND environment=$3 AND employee=$4 AND id=$5 AND retired_at IS NULL`, issued, p.Tenant, p.Environment, p.Employee, old.ID); e != nil {
			return Claim{}, false, Internal
		}
	}
	if _, e = t.ExecContext(ctx, `INSERT INTO task_runtime.claims(tenant,environment,employee,id,task_id,attempt_id,epoch,mode,holder,lane,delegation_ref,issued_at,expires_at,recovery_evidence_ref) VALUES($1,$2,$3,$4,$5,$6,$7,'BACKGROUND',$8,$9,$10,$11,$12,$13)`, p.Tenant, p.Environment, p.Employee, c.ID, c.Task, c.Attempt, c.Epoch, w.Worker, w.Lane, c.Delegation, issued, c.Expires, proof); e != nil {
		return Claim{}, false, Internal
	}
	if _, e = t.ExecContext(ctx, `UPDATE task_runtime.tasks SET stage='CLAIMED',updated_at=$1 WHERE tenant=$2 AND environment=$3 AND employee=$4 AND id=$5`, issued, p.Tenant, p.Environment, p.Employee, v.taskID); e != nil {
		return Claim{}, false, Internal
	}
	return c, true, nil
}
func (s *WorkerService) current(ctx context.Context, t *sql.Tx, w WorkerPrincipal, task, claim, action string) (Principal, lockedTask, storedClaim, error) {
	var employee string
	e := t.QueryRowContext(ctx, `SELECT employee FROM task_runtime.claims WHERE tenant=$1 AND environment=$2 AND task_id=$3 AND id=$4 AND holder=$5 AND mode='BACKGROUND' AND lane=$6`, w.Tenant, w.Environment, task, claim, w.Worker, w.Lane).Scan(&employee)
	if e != nil {
		return Principal{}, lockedTask{}, storedClaim{}, readError(e)
	}
	p, v, e := s.lockOwner(ctx, t, w, task, employee)
	if e != nil {
		return p, v, storedClaim{}, e
	}
	c, e := s.task.currentClaim(ctx, t, p, task)
	if errors.Is(e, NotFound) {
		e = Conflict
	}
	if e != nil {
		return p, v, c, e
	}
	// Cancellation permits notification and evidence-backed completion, not new execution.
	stopping := v.status == "CANCEL_REQUESTED" && (action == "worker.claim.complete" || action == "worker.claim.renew")
	if !workerMatch(w, v, c) || c.ID != claim || (!liveTask(v) && !stopping) {
		return p, v, c, Conflict
	}
	if e = s.permit(ctx, w, p, v, action); e != nil {
		return p, v, c, e
	}
	if e = s.authorize(ctx, w, action); e != nil {
		return p, v, c, e
	}
	now, e := clock(ctx, t)
	if e != nil {
		return p, v, c, e
	}
	if !now.Before(c.Expires) {
		return p, v, c, Conflict
	}
	return p, v, c, nil
}

type WorkerRenewal struct {
	Claim
	NextAction string `json:"next_action"`
}

func (s *WorkerService) Renew(
	ctx context.Context, w WorkerPrincipal, key, task, claim string, epoch int64,
) (WorkerRenewal, error) {
	const action = "worker.claim.renew"
	out := WorkerRenewal{NextAction: "CONTINUE"}
	if !keyPattern.MatchString(key) || !id(task) || !id(claim) || epoch < 1 || epoch > maxEpoch {
		return WorkerRenewal{}, Invalid
	}
	if e := s.authorize(ctx, w, action); e != nil {
		return WorkerRenewal{}, e
	}
	d := digest(struct {
		Task, Claim string
		Epoch       int64
	}{task, claim, epoch})
	t, e := s.task.begin(ctx, workerScope(w))
	if e != nil {
		return WorkerRenewal{}, e
	}
	defer t.Rollback()
	if e = workerLock(ctx, t, w, action, key); e != nil {
		return WorkerRenewal{}, e
	}
	old, found, e := s.replay(ctx, t, w, action, key, d)
	if e != nil {
		return WorkerRenewal{}, e
	}
	// Read under the task lock, even on replay: a historical CONTINUE must
	// not override an authoritative cancellation or an expired claim.
	p, v, c, e := s.current(ctx, t, w, task, claim, action)
	if e != nil {
		return WorkerRenewal{}, e
	}
	if c.Epoch != epoch {
		return WorkerRenewal{}, Conflict
	}
	out.Claim = c.Claim
	if v.status == "CANCEL_REQUESTED" {
		out.NextAction = "CANCEL"
	}
	if found {
		if json.Unmarshal(old.raw, &out.Claim) != nil || !old.matches(&out.Claim) {
			return WorkerRenewal{}, Internal
		}
		return out, nil
	}
	now, e := clock(ctx, t)
	if e != nil {
		return WorkerRenewal{}, e
	}
	if !now.Before(c.Expires) {
		return WorkerRenewal{}, Conflict
	}
	// Keep the evidence window unchanged for a stopping worker.
	if out.NextAction == "CONTINUE" {
		out.Expires = maxTime(c.Expires, now.Add(s.ttl).Truncate(time.Microsecond))
		if e = extendWorkerClaim(ctx, t, p, out.Claim); e != nil {
			return WorkerRenewal{}, e
		}
	}
	if e = writeWorkerReceipt(ctx, t, w, action, key, d, p, &out.Claim, out.Claim, now); e != nil {
		return WorkerRenewal{}, e
	}
	if e = commit(t); e != nil {
		return WorkerRenewal{}, e
	}
	return out, nil
}

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func extendWorkerClaim(ctx context.Context, t *sql.Tx, p Principal, c Claim) error {
	// The database clock is the final fence if the lease expires during this command.
	updated, e := t.ExecContext(ctx, `UPDATE task_runtime.claims SET expires_at=$1
		WHERE tenant=$2 AND environment=$3 AND employee=$4 AND id=$5
		AND retired_at IS NULL AND expires_at>clock_timestamp()`, c.Expires, p.Tenant, p.Environment, p.Employee, c.ID)
	if e != nil {
		var state interface{ SQLState() string }
		if errors.As(e, &state) && state.SQLState() == "23514" {
			return Conflict
		}
		return Internal
	}
	if n, e := updated.RowsAffected(); e != nil || n != 1 {
		return Conflict
	}
	return nil
}
func (s *WorkerService) Read(ctx context.Context, w WorkerPrincipal, task, claim string) (Claim, error) {
	const action = "worker.claim.read"
	if !id(task) || !id(claim) {
		return Claim{}, Invalid
	}
	if e := s.authorize(ctx, w, action); e != nil {
		return Claim{}, e
	}
	t, e := s.task.begin(ctx, workerScope(w))
	if e != nil {
		return Claim{}, e
	}
	defer t.Rollback()
	_, _, c, e := s.current(ctx, t, w, task, claim, action)
	if e != nil {
		return Claim{}, e
	}
	return c.Claim, nil
}

// Execution recovery must authenticate gateway/identity audience separately,
// with proof of the actual workload, before calling either of these methods.
func (s *WorkerService) ReadBinding(
	ctx context.Context, w WorkerPrincipal, task, attempt, claim string, epoch int64,
) (WorkerBinding, Config, error) {
	return s.readExecution(ctx, w, task, attempt, claim, epoch, workerBindingAction)
}

// 两类读端口共享租约检查，但必须查验各自动作的精确任务授权。
// action 由内部调用方固定，不能从请求读取。
func (s *WorkerService) readExecution(
	ctx context.Context, w WorkerPrincipal, task, attempt, claim string, epoch int64, action string,
) (WorkerBinding, Config, error) {
	if !id(task) || !id(attempt) || !id(claim) || epoch < 1 || epoch > maxEpoch {
		return WorkerBinding{}, Config{}, Invalid
	}
	if e := s.authorize(ctx, w, action); e != nil {
		return WorkerBinding{}, Config{}, e
	}
	t, e := s.task.begin(ctx, workerScope(w))
	if e != nil {
		return WorkerBinding{}, Config{}, e
	}
	defer t.Rollback()
	p, v, c, e := s.current(ctx, t, w, task, claim, action)
	if e != nil {
		return WorkerBinding{}, Config{}, e
	}
	if v.attempt != attempt || c.Epoch != epoch {
		return WorkerBinding{}, Config{}, Conflict
	}
	if v.config.HarnessPlan != nil {
		readCtx, cancel := context.WithDeadline(ctx, c.Expires)
		defer cancel()
		if e = authorityError(s.task.authority.Confirm(readCtx, p, v.config)); e != nil {
			return WorkerBinding{}, Config{}, e
		}
		if readCtx.Err() != nil {
			return WorkerBinding{}, Config{}, Conflict
		}
	}
	return workerBinding(w, p, v, c.Claim), v.config, nil
}
