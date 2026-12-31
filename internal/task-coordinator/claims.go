package taskcoordinator

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

const maxEpoch int64 = 9007199254740991

type Claim struct {
	ID         string    `json:"claim_id"`
	Task       string    `json:"task_id"`
	Attempt    string    `json:"attempt_id"`
	Epoch      int64     `json:"epoch"`
	Expires    time.Time `json:"expires_at"`
	Delegation string    `json:"delegation_ref"`
}
type ExecutionBinding struct {
	Claim
	Mode        string  `json:"execution_mode"`
	Device      string  `json:"device_ref"`
	Config      Ref     `json:"effective_runtime_config_ref"`
	Tenant      string  `json:"tenant_ref"`
	Employee    string  `json:"employee_id"`
	Project     *string `json:"project_ref"`
	Environment string  `json:"environment_ref"`
	Lane        string  `json:"lane_key"`
}

// ClaimAuthority is independent from task acceptance. The caller must verify
// the actual managed device (not a self-declared header), current task/model/
// material permission, and the current platform session. Bootstrap returns an
// identity-authority-owned opaque introduction reference for this exact prospective
// claim, NEVER a bearer credential. It must not allow credential issuance before
// the committed execution binding can be read back; abandoned proposals are inert.
// RecoveryProof is read-only authoritative evidence of the old epoch's permanent
// fencing and safe resumption. Expiration alone is NOT recovery evidence. Unknown
// external effects or a missing proof must return an error, not a successful proof.
type ClaimAuthority interface {
	CheckClaim(context.Context, Principal, Input, Config) error
	Bootstrap(context.Context, Principal, ExecutionBinding) (string, error)
	RecoveryProof(context.Context, Principal, ExecutionBinding) (string, error)
}

// NewWithClaims opts in to LOCAL leases. No default fake identity or recovery adapter.
func NewWithClaims(db *sql.DB, a Authority, previewTTL time.Duration, l ClaimAuthority, leaseTTL time.Duration) (*Service, error) {
	s, e := New(db, a, previewTTL)
	if e != nil {
		return nil, e
	}
	if l == nil || leaseTTL <= 0 || leaseTTL > 15*time.Minute {
		return nil, Invalid
	}
	s.leases = l
	s.leaseTTL = leaseTTL
	return s, nil
}

type lockedTask struct {
	taskID, attempt, operation, status, device, lane string
	input                                            Input
	config                                           Config
}
type storedClaim struct {
	Claim
	holder, mode, lane string
	retired            *time.Time
}

// Shared task row lock is the serialization point for claim, renew, future
// cancel/event/result and EXECUTE checks. Lock order: command, then task.
// The current slice only has a single attempt; later attempts must use the same lock.
func (s *Service) lockTask(ctx context.Context, t *sql.Tx, p Principal, taskID string) (lockedTask, error) {
	v, e := s.lockOwnedTask(ctx, t, p, taskID)
	if e == nil && v.input.Mode != "LOCAL" {
		return v, Conflict
	}
	return v, e
}

func (s *Service) lockOwnedTask(ctx context.Context, t *sql.Tx, p Principal, taskID string) (lockedTask, error) {
	var v lockedTask
	var raw []byte
	e := t.QueryRowContext(ctx, `SELECT id,status,device,lane,input FROM task_runtime.tasks WHERE tenant=$1 AND environment=$2 AND employee=$3 AND id=$4 FOR UPDATE`, p.Tenant, p.Environment, p.Employee, taskID).Scan(&v.taskID, &v.status, &v.device, &v.lane, &raw)
	if e != nil {
		return v, readError(e)
	}
	if v.device != p.Device || v.lane != p.Lane {
		return v, NotFound
	}
	if json.Unmarshal(raw, &v.input) != nil {
		return v, Internal
	}
	var cRaw []byte
	var r Ref
	var expires time.Time
	var cfgDevice, cfgLane string
	e = t.QueryRowContext(ctx, `SELECT a.id,o.id,a.config_id,a.config_version,a.config_digest,c.profile,c.expires_at,c.device,c.lane FROM task_runtime.attempts a JOIN task_runtime.operations o ON (o.tenant,o.environment,o.employee,o.task_id,o.attempt_id)=(a.tenant,a.environment,a.employee,a.task_id,a.id) JOIN task_runtime.configs c ON (c.tenant,c.environment,c.employee,c.id,c.version_id,c.digest)=(a.tenant,a.environment,a.employee,a.config_id,a.config_version,a.config_digest) WHERE a.tenant=$1 AND a.environment=$2 AND a.employee=$3 AND a.task_id=$4 ORDER BY a.ordinal DESC LIMIT 1`, p.Tenant, p.Environment, p.Employee, taskID).Scan(&v.attempt, &v.operation, &r.ID, &r.Version, &r.Digest, &cRaw, &expires, &cfgDevice, &cfgLane)
	if e != nil {
		return v, readError(e)
	}
	if cfgDevice != p.Device || cfgLane != p.Lane || json.Unmarshal(cRaw, &v.config) != nil || v.config.Ref != r || configDigest(p, v.config) != r.Digest || !expires.Equal(v.config.Expires) || !validateFacts(p, resolution(v.input), v.config.ConfigFacts) {
		return v, Internal
	}
	return v, nil
}
func (s *Service) currentClaim(ctx context.Context, t *sql.Tx, p Principal, task string) (storedClaim, error) {
	var c storedClaim
	e := t.QueryRowContext(ctx, `SELECT id,task_id,attempt_id,epoch,expires_at,delegation_ref,holder,mode,lane,retired_at FROM task_runtime.claims WHERE tenant=$1 AND environment=$2 AND employee=$3 AND task_id=$4 AND retired_at IS NULL`, p.Tenant, p.Environment, p.Employee, task).Scan(&c.ID, &c.Task, &c.Attempt, &c.Epoch, &c.Expires, &c.Delegation, &c.holder, &c.mode, &c.lane, &c.retired)
	if e != nil {
		return c, readError(e)
	}
	return c, nil
}
func claimMatches(p Principal, v lockedTask, c storedClaim) bool {
	return c.Task == v.taskID && c.Attempt == v.attempt && c.holder == p.Device && c.mode == "LOCAL" && c.lane == p.Lane && c.retired == nil && c.Epoch > 0 && id(c.Delegation)
}
func binding(p Principal, v lockedTask, c Claim) ExecutionBinding {
	return ExecutionBinding{Claim: c, Mode: "LOCAL", Device: p.Device, Config: v.config.Ref, Tenant: p.Tenant, Employee: p.Employee, Project: project(v.input.Project), Environment: p.Environment, Lane: p.Lane}
}
func liveTask(v lockedTask) bool {
	return v.status == "QUEUED" || v.status == "RUNNING" || v.status == "RECOVERING"
}
func (s *Service) verifyLive(ctx context.Context, p Principal, v lockedTask) error {
	if !liveTask(v) {
		return Conflict
	}
	if e := authorityError(s.leases.CheckClaim(ctx, p, v.input, v.config)); e != nil {
		return e
	}
	// The previously accepted config is retained past preview expiry. Recheck exact
	// resources and current binding generation; never swap it with a fresh config.
	return authorityError(s.authority.Confirm(ctx, p, v.config))
}
func claimLock(ctx context.Context, t *sql.Tx, p Principal, action, key string) error {
	if _, e := t.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, digest([]string{p.Tenant, p.Environment, p.Employee, action, key})); e != nil {
		return Internal
	}
	return nil
}
func (s *Service) claimReplay(ctx context.Context, t *sql.Tx, p Principal, action, key, d string) (Claim, bool, error) {
	var c Claim
	var raw []byte
	var h, mode, old, task, attempt, claim string
	var epoch int64
	e := t.QueryRowContext(ctx, `SELECT holder,mode,request_digest,receipt,task_id,attempt_id,claim_id,epoch FROM task_runtime.claim_commands WHERE tenant=$1 AND environment=$2 AND employee=$3 AND action=$4 AND command_key=$5`, p.Tenant, p.Environment, p.Employee, action, key).Scan(&h, &mode, &old, &raw, &task, &attempt, &claim, &epoch)
	if errors.Is(e, sql.ErrNoRows) {
		return c, false, nil
	}
	if e != nil {
		return c, false, Internal
	}
	if h != p.Device || mode != "LOCAL" {
		return c, true, NotFound
	}
	if json.Unmarshal(raw, &c) != nil || c.ID != claim || c.Task != task || c.Attempt != attempt || c.Epoch != epoch || !id(c.Delegation) || c.Epoch < 1 {
		return Claim{}, true, Internal
	}
	if e = s.authorize(ctx, p, "task.claim.read", c.Task); e != nil {
		return Claim{}, true, e
	}
	if e = s.authorize(ctx, p, "task.read", c.Task); e != nil {
		return Claim{}, true, e
	}
	v, e := s.lockTask(ctx, t, p, c.Task)
	if e != nil {
		return Claim{}, true, e
	}
	if e = authorityError(s.leases.CheckClaim(ctx, p, v.input, v.config)); e != nil {
		return Claim{}, true, e
	}
	if e = s.authorize(ctx, p, action, c.Task); e != nil {
		return Claim{}, true, e
	}
	if old != d {
		return Claim{}, true, KeyConflict
	}
	return c, true, nil
}
func writeClaimReceipt(ctx context.Context, t *sql.Tx, p Principal, action, key, d string, c Claim, now time.Time) error {
	if _, e := t.ExecContext(ctx, `INSERT INTO task_runtime.claim_commands(tenant,environment,employee,holder,mode,action,command_key,request_digest,task_id,attempt_id,claim_id,epoch,receipt,created_at) VALUES($1,$2,$3,$4,'LOCAL',$5,$6,$7,$8,$9,$10,$11,$12,$13)`, p.Tenant, p.Environment, p.Employee, p.Device, action, key, d, c.Task, c.Attempt, c.ID, c.Epoch, encode(c), now); e != nil {
		return Internal
	}
	if _, e := t.ExecContext(ctx, `INSERT INTO task_runtime.claim_audit_outbox(tenant,environment,employee,holder,mode,action,command_key,created_at) VALUES($1,$2,$3,$4,'LOCAL',$5,$6,$7)`, p.Tenant, p.Environment, p.Employee, p.Device, action, key, now); e != nil {
		return Internal
	}
	return nil
}

func (s *Service) ClaimLocal(ctx context.Context, p Principal, key, task, attempt string) (Claim, error) {
	if s.leases == nil {
		return Claim{}, PolicyDown
	}
	if !keyPattern.MatchString(key) || !id(task) || !id(attempt) {
		return Claim{}, Invalid
	}
	if e := s.authorize(ctx, p, "task.claim", task); e != nil {
		return Claim{}, e
	}
	d := digest([]string{task, attempt})
	t, e := s.begin(ctx, p)
	if e != nil {
		return Claim{}, e
	}
	defer t.Rollback()
	if e = claimLock(ctx, t, p, "task.claim", key); e != nil {
		return Claim{}, e
	}
	if c, found, e := s.claimReplay(ctx, t, p, "task.claim", key, d); found || e != nil {
		return c, e
	}
	v, e := s.lockTask(ctx, t, p, task)
	if e != nil {
		return Claim{}, e
	}
	if v.attempt != attempt {
		return Claim{}, Conflict
	}
	if e = s.verifyLive(ctx, p, v); e != nil {
		return Claim{}, e
	}
	now, e := clock(ctx, t)
	if e != nil {
		return Claim{}, e
	}
	old, e := s.currentClaim(ctx, t, p, task)
	epoch := int64(1)
	var proof any
	if e == nil {
		if !claimMatches(p, v, old) || now.Before(old.Expires) || old.Epoch == maxEpoch {
			return Claim{}, Conflict
		}
		// The old reference remains in storage; no reuse or new epoch on timeout alone.
		evidence, x := s.leases.RecoveryProof(ctx, p, binding(p, v, old.Claim))
		if x != nil {
			return Claim{}, authorityError(x)
		}
		if !id(evidence) {
			return Claim{}, PolicyDown
		}
		proof = evidence
		epoch = old.Epoch + 1
	} else if !errors.Is(e, NotFound) {
		return Claim{}, e
	} else if v.status != "QUEUED" {
		return Claim{}, Conflict
	}
	n, e := newID()
	if e != nil {
		return Claim{}, Internal
	}
	now, e = clock(ctx, t)
	if e != nil {
		return Claim{}, e
	}
	c := Claim{ID: n, Task: task, Attempt: attempt, Epoch: epoch, Expires: now.Add(s.leaseTTL).Truncate(time.Microsecond)}
	c.Delegation, e = s.leases.Bootstrap(ctx, p, binding(p, v, c))
	if e != nil {
		return Claim{}, authorityError(e)
	}
	if !id(c.Delegation) {
		return Claim{}, PolicyDown
	}
	if e = s.authorize(ctx, p, "task.claim", task); e != nil {
		return Claim{}, e
	}
	if e = s.verifyLive(ctx, p, v); e != nil {
		return Claim{}, e
	}
	issued, e := clock(ctx, t)
	if e != nil {
		return Claim{}, e
	}
	if !issued.Before(c.Expires) {
		return Claim{}, Conflict
	}
	if epoch > 1 {
		if _, e = t.ExecContext(ctx, `UPDATE task_runtime.claims SET retired_at=$1 WHERE tenant=$2 AND environment=$3 AND employee=$4 AND id=$5 AND retired_at IS NULL`, issued, p.Tenant, p.Environment, p.Employee, old.ID); e != nil {
			return Claim{}, Internal
		}
	}
	if _, e = t.ExecContext(ctx, `INSERT INTO task_runtime.claims(tenant,environment,employee,id,task_id,attempt_id,epoch,mode,holder,lane,delegation_ref,issued_at,expires_at,recovery_evidence_ref) VALUES($1,$2,$3,$4,$5,$6,$7,'LOCAL',$8,$9,$10,$11,$12,$13)`, p.Tenant, p.Environment, p.Employee, c.ID, c.Task, c.Attempt, c.Epoch, p.Device, p.Lane, c.Delegation, issued, c.Expires, proof); e != nil {
		return Claim{}, Internal
	}
	// A lease is not evidence of a model call or a task execution event.
	if _, e = t.ExecContext(ctx, `UPDATE task_runtime.tasks SET stage='CLAIMED',updated_at=$1 WHERE tenant=$2 AND environment=$3 AND employee=$4 AND id=$5`, issued, p.Tenant, p.Environment, p.Employee, task); e != nil {
		return Claim{}, Internal
	}
	if e = writeClaimReceipt(ctx, t, p, "task.claim", key, d, c, issued); e != nil {
		return Claim{}, e
	}
	if e = commit(t); e != nil {
		return Claim{}, e
	}
	return c, nil
}
func (s *Service) RenewLocal(ctx context.Context, p Principal, key, task, claim string, epoch int64) (Claim, error) {
	if s.leases == nil {
		return Claim{}, PolicyDown
	}
	if !keyPattern.MatchString(key) || !id(task) || !id(claim) || epoch < 1 || epoch > maxEpoch {
		return Claim{}, Invalid
	}
	if e := s.authorize(ctx, p, "task.claim.renew", task); e != nil {
		return Claim{}, e
	}
	d := digest(struct {
		Task, Claim string
		Epoch       int64
	}{task, claim, epoch})
	t, e := s.begin(ctx, p)
	if e != nil {
		return Claim{}, e
	}
	defer t.Rollback()
	if e = claimLock(ctx, t, p, "task.claim.renew", key); e != nil {
		return Claim{}, e
	}
	if c, found, e := s.claimReplay(ctx, t, p, "task.claim.renew", key, d); found || e != nil {
		return c, e
	}
	v, e := s.lockTask(ctx, t, p, task)
	if e != nil {
		return Claim{}, e
	}
	c, e := s.currentClaim(ctx, t, p, task)
	if e != nil {
		return Claim{}, e
	}
	if !claimMatches(p, v, c) || c.ID != claim || c.Epoch != epoch {
		return Claim{}, Conflict
	}
	if e = s.verifyLive(ctx, p, v); e != nil {
		return Claim{}, e
	}
	if e = s.authorize(ctx, p, "task.claim.renew", task); e != nil {
		return Claim{}, e
	}
	now, e := clock(ctx, t)
	if e != nil {
		return Claim{}, e
	}
	if !now.Before(c.Expires) {
		return Claim{}, Conflict
	}
	next := now.Add(s.leaseTTL).Truncate(time.Microsecond)
	if next.After(c.Expires) {
		c.Expires = next
	}
	updated, e := t.ExecContext(ctx, `UPDATE task_runtime.claims SET expires_at=$1 WHERE tenant=$2 AND environment=$3 AND employee=$4 AND id=$5 AND retired_at IS NULL AND expires_at>clock_timestamp()`, c.Expires, p.Tenant, p.Environment, p.Employee, c.ID)
	if e != nil {
		var state interface{ SQLState() string }
		if errors.As(e, &state) && state.SQLState() == "23514" {
			return Claim{}, Conflict
		}
		return Claim{}, Internal
	}
	if rows, err := updated.RowsAffected(); err != nil || rows != 1 {
		return Claim{}, Conflict
	}
	if e = writeClaimReceipt(ctx, t, p, "task.claim.renew", key, d, c.Claim, now); e != nil {
		return Claim{}, e
	}
	if e = commit(t); e != nil {
		return Claim{}, e
	}
	return c.Claim, nil
}
func (s *Service) readCurrent(ctx context.Context, p Principal, task, attempt, claim string, epoch int64, action string) (ExecutionBinding, Config, error) {
	if s.leases == nil {
		return ExecutionBinding{}, Config{}, PolicyDown
	}
	if !id(task) || !id(claim) || (attempt != "" && !id(attempt)) || epoch < 0 || epoch > maxEpoch {
		return ExecutionBinding{}, Config{}, Invalid
	}
	if e := s.authorize(ctx, p, action, task); e != nil {
		return ExecutionBinding{}, Config{}, e
	}
	t, e := s.begin(ctx, p)
	if e != nil {
		return ExecutionBinding{}, Config{}, e
	}
	defer t.Rollback()
	v, e := s.lockTask(ctx, t, p, task)
	if e != nil {
		return ExecutionBinding{}, Config{}, e
	}
	c, e := s.currentClaim(ctx, t, p, task)
	if e != nil {
		return ExecutionBinding{}, Config{}, e
	}
	if !claimMatches(p, v, c) || c.ID != claim || (attempt != "" && v.attempt != attempt) || (epoch != 0 && c.Epoch != epoch) {
		return ExecutionBinding{}, Config{}, Conflict
	}
	if e = s.verifyLive(ctx, p, v); e != nil {
		return ExecutionBinding{}, Config{}, e
	}
	if e = s.authorize(ctx, p, action, task); e != nil {
		return ExecutionBinding{}, Config{}, e
	}
	now, e := clock(ctx, t)
	if e != nil {
		return ExecutionBinding{}, Config{}, e
	}
	if !now.Before(c.Expires) {
		return ExecutionBinding{}, Config{}, Conflict
	}
	return binding(p, v, c.Claim), v.config, nil
}
func (s *Service) GetLocalClaim(ctx context.Context, p Principal, task, claim string) (Claim, error) {
	b, _, e := s.readCurrent(ctx, p, task, "", claim, 0, "task.claim.read")
	return b.Claim, e
}
func (s *Service) ReadLocalBinding(ctx context.Context, p Principal, task, attempt, claim string, epoch int64) (ExecutionBinding, error) {
	if !id(attempt) || epoch < 1 {
		return ExecutionBinding{}, Invalid
	}
	b, _, e := s.readCurrent(ctx, p, task, attempt, claim, epoch, "task.execution-binding.read")
	return b, e
}
func (s *Service) ReadExecutionConfig(ctx context.Context, p Principal, r Ref, task, attempt, claim string, epoch int64) (Config, error) {
	if !r.valid() || !id(attempt) || epoch < 1 {
		return Config{}, Invalid
	}
	if e := s.authorize(ctx, p, "runtime.configuration.read", r.ID); e != nil {
		return Config{}, e
	}
	b, c, e := s.readCurrent(ctx, p, task, attempt, claim, epoch, "task.execution-binding.read")
	if e != nil {
		return Config{}, e
	}
	if b.Config != r {
		return Config{}, Conflict
	}
	return c, nil
}
