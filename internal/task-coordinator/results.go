package taskcoordinator

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

type ClaimEvent struct {
	ID       string `json:"event_id"`
	Epoch    int64  `json:"epoch"`
	Sequence int64  `json:"sequence"`
	Type     string `json:"type"`
	Summary  string `json:"summary"`
}
type Result struct {
	Epoch     int64  `json:"epoch"`
	Outcome   string `json:"outcome"`
	Artifacts []Ref  `json:"artifact_refs"`
	Failure   *int64 `json:"failure_code,omitempty"`
}
type TaskEvent struct {
	ID       string    `json:"event_id"`
	Sequence int64     `json:"sequence"`
	Task     string    `json:"task_id"`
	Attempt  string    `json:"attempt_id"`
	Type     string    `json:"type"`
	At       time.Time `json:"occurred_at"`
	Summary  string    `json:"summary"`
	Artifact *Ref      `json:"artifact_ref"`
}

// ResultEvidence is obtained only from authoritative sources, never a client's
// outcome. Verified requires exact original task/claim, trusted terminal proof,
// permanently fenced future calls, settled or safely reconciled physical effects,
// verification of every immutable artifact and registered asynchronous failure
// semantics. Unknown is explicitly distinct; the reported result is not evidence.
type ResultEvidence struct {
	Verified  bool
	Reference string
	Outcome   string
	Artifacts []Ref
	Failure   *int64
}
type ResultAuthority interface {
	VerifyResult(context.Context, Principal, ExecutionBinding, Result) (ResultEvidence, error)
	// AuthorizeArtifacts must check current source visibility, not just task access.
	AuthorizeArtifacts(context.Context, Principal, []Ref) error
}

func NewWithResults(db *sql.DB, a Authority, previewTTL time.Duration, l ClaimAuthority, leaseTTL time.Duration, r ResultAuthority) (*Service, error) {
	s, e := NewWithClaims(db, a, previewTTL, l, leaseTTL)
	if e != nil {
		return nil, e
	}
	if r == nil {
		return nil, Invalid
	}
	s.results = r
	return s, nil
}
func terminal(status string) bool {
	return status == "SUCCEEDED" || status == "FAILED" || status == "CANCELLED"
}
func (s *Service) visibleSnapshot(ctx context.Context, p Principal, v Task) (Task, error) {
	if len(v.Artifacts) > 0 {
		if s.results == nil {
			return Task{}, PolicyDown
		}
		if e := authorityError(s.results.AuthorizeArtifacts(ctx, p, v.Artifacts)); e != nil {
			return Task{}, e
		}
	}
	return v, nil
}
func validResult(r Result) bool {
	if r.Epoch < 1 || r.Epoch > maxEpoch || !terminal(r.Outcome) || r.Artifacts == nil || len(r.Artifacts) > 100 {
		return false
	}
	if (r.Outcome == "FAILED") != (r.Failure != nil) {
		return false
	}
	// 报文只接受六位异步错误码；具体登记和结果真实性仍由权威证据确认。
	if r.Failure != nil && (*r.Failure < 100000 || *r.Failure > 999999) {
		return false
	}
	seen := map[Ref]bool{}
	for _, v := range r.Artifacts {
		if !v.valid() || seen[v] {
			return false
		}
		seen[v] = true
	}
	return true
}
func (s *Service) stateReplay(ctx context.Context, t *sql.Tx, p Principal, action, key, d string) (Task, bool, error) {
	var raw []byte
	var task, attempt, holder, old string
	e := t.QueryRowContext(ctx, `SELECT holder,task_id,attempt_id,request_digest,receipt FROM task_runtime.state_commands WHERE tenant=$1 AND environment=$2 AND employee=$3 AND action=$4 AND command_key=$5`, p.Tenant, p.Environment, p.Employee, action, key).Scan(&holder, &task, &attempt, &old, &raw)
	if errors.Is(e, sql.ErrNoRows) {
		return Task{}, false, nil
	}
	if e != nil {
		return Task{}, false, Internal
	}
	if holder != p.Device {
		return Task{}, true, NotFound
	}
	if e = s.authorize(ctx, p, "task.read", task); e != nil {
		return Task{}, true, e
	}
	v, e := s.lockOwnedTask(ctx, t, p, task)
	if e != nil {
		return Task{}, true, e
	}
	if action != "task.cancel" {
		if e = authorityError(s.leases.CheckClaim(ctx, p, v.input, v.config)); e != nil {
			return Task{}, true, e
		}
	}
	if e = s.authorize(ctx, p, action, task); e != nil {
		return Task{}, true, e
	}
	var snap Task
	decoded := json.Unmarshal(raw, &snap) == nil
	// 已持久处理结果只按现时查证权、原键原报文与原坐标读回，不恢复写权。
	if e = storedResultReadback(StoredReceiptFacts{
		ReadAuthority: true, ActionAuthority: true, OriginalKey: true,
		SameKeyDigest: old == d, ReceiptDecoded: decoded,
		OriginalCoordinates: decoded && snap.ID == task && snap.Attempt == attempt,
	}); e != nil {
		return Task{}, true, e
	}
	snap, e = s.visibleSnapshot(ctx, p, snap)
	return snap, true, e
}
func saveStateReceipt(ctx context.Context, t *sql.Tx, p Principal, action, key, d string, v Task, now time.Time) error {
	if _, e := t.ExecContext(ctx, `INSERT INTO task_runtime.state_commands(tenant,environment,employee,holder,action,command_key,request_digest,task_id,attempt_id,receipt,created_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`, p.Tenant, p.Environment, p.Employee, p.Device, action, key, d, v.ID, v.Attempt, encode(v), now); e != nil {
		return Internal
	}
	if _, e := t.ExecContext(ctx, `INSERT INTO task_runtime.state_audit_outbox(tenant,environment,employee,action,command_key,created_at) VALUES($1,$2,$3,$4,$5,$6)`, p.Tenant, p.Environment, p.Employee, action, key, now); e != nil {
		return Internal
	}
	return nil
}

// stateBegin serializes the command before the root task. All mutation paths
// share this lock order with claim/renew, including distinct idempotency keys.
func (s *Service) stateBegin(ctx context.Context, p Principal, action, key, task, d string) (*sql.Tx, lockedTask, *Task, error) {
	if s.results == nil {
		return nil, lockedTask{}, nil, PolicyDown
	}
	if !id(task) || !keyPattern.MatchString(key) {
		return nil, lockedTask{}, nil, Invalid
	}
	if e := s.authorize(ctx, p, action, task); e != nil {
		return nil, lockedTask{}, nil, e
	}
	t, e := s.begin(ctx, p)
	if e != nil {
		return nil, lockedTask{}, nil, e
	}
	if e = claimLock(ctx, t, p, action, key); e != nil {
		t.Rollback()
		return nil, lockedTask{}, nil, e
	}
	if snap, found, e := s.stateReplay(ctx, t, p, action, key, d); found || e != nil {
		t.Rollback()
		if e != nil {
			return nil, lockedTask{}, nil, e
		}
		return nil, lockedTask{}, &snap, nil
	}
	v, e := s.lockOwnedTask(ctx, t, p, task)
	if e != nil {
		t.Rollback()
		return nil, v, nil, e
	}
	return t, v, nil, nil
}
func (s *Service) finishState(ctx context.Context, t *sql.Tx, p Principal, action, key, d, task string, now time.Time) (Task, error) {
	if e := s.authorize(ctx, p, "task.read", task); e != nil {
		return Task{}, e
	}
	v, e := s.taskSnapshot(ctx, t, p, task)
	if e != nil {
		return Task{}, e
	}
	v, e = s.visibleSnapshot(ctx, p, v)
	if e != nil {
		return Task{}, e
	}
	if e = saveStateReceipt(ctx, t, p, action, key, d, v, now); e != nil {
		return Task{}, e
	}
	if e = commit(t); e != nil {
		return Task{}, e
	}
	return v, nil
}
func updateState(ctx context.Context, t *sql.Tx, p Principal, v lockedTask, status, stage, opStatus string, failure *int64, artifacts []Ref, now time.Time) (int64, error) {
	var seq int64
	e := t.QueryRowContext(ctx, `UPDATE task_runtime.tasks SET status=$1,stage=$2,updated_at=$3,snapshot_sequence=snapshot_sequence+1,artifact_refs=COALESCE($4::jsonb,artifact_refs) WHERE tenant=$5 AND environment=$6 AND employee=$7 AND id=$8 AND snapshot_sequence<9007199254740991 RETURNING snapshot_sequence`, status, stage, now, nullableArtifacts(artifacts), p.Tenant, p.Environment, p.Employee, v.taskID).Scan(&seq)
	if e != nil {
		return 0, Internal
	}
	r, e := t.ExecContext(ctx, `UPDATE task_runtime.operations SET status=$1,failure_code=$2,updated_at=$3 WHERE tenant=$4 AND environment=$5 AND employee=$6 AND id=$7`, opStatus, failure, now, p.Tenant, p.Environment, p.Employee, v.operation)
	if e != nil {
		return 0, Internal
	}
	if n, e := r.RowsAffected(); e != nil || n != 1 {
		return 0, Internal
	}
	return seq, nil
}
func nullableArtifacts(refs []Ref) any {
	if refs == nil {
		return nil
	}
	return encode(refs)
}
func internalEvent(ctx context.Context, t *sql.Tx, p Principal, v lockedTask, seq int64, kind, summary string, now time.Time) error {
	n, e := newID()
	if e != nil {
		return Internal
	}
	if _, e = t.ExecContext(ctx, `INSERT INTO task_runtime.events(tenant,environment,employee,task_id,attempt_id,event_id,sequence,type,summary,occurred_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, p.Tenant, p.Environment, p.Employee, v.taskID, v.attempt, n, seq, kind, summary, now); e != nil {
		return Internal
	}
	return nil
}

func (s *Service) Cancel(ctx context.Context, p Principal, key, task, reason string) (Task, error) {
	if !validText(reason, 4096) {
		return Task{}, Invalid
	}
	const action = "task.cancel"
	d := digest([]string{task, reason})
	t, v, replay, e := s.stateBegin(ctx, p, action, key, task, d)
	if e != nil {
		return Task{}, e
	}
	if replay != nil {
		return *replay, nil
	}
	defer t.Rollback()
	if e = s.authorize(ctx, p, action, task); e != nil {
		return Task{}, e
	}
	now, e := clock(ctx, t)
	if e != nil {
		return Task{}, e
	}
	if terminal(v.status) || v.status == "CANCEL_REQUESTED" {
		return s.finishState(ctx, t, p, action, key, d, task, now)
	}
	status, stage, opStatus, e := cancellationState(ctx, t, p, v)
	if e != nil {
		return Task{}, e
	}
	seq, e := updateState(ctx, t, p, v, status, stage, opStatus, nil, nil, now)
	if e != nil {
		return Task{}, e
	}
	if e = internalEvent(ctx, t, p, v, seq, "CANCEL_REQUESTED", reason, now); e != nil {
		return Task{}, e
	}
	return s.finishState(ctx, t, p, action, key, d, task, now)
}

// cancellationState 只在原任务锁内用 Harness 领取历史证明未发放执行资格。
// 未知执行分支不能复用该证据；Engine 派发有独立受理和停止事实。
func cancellationState(ctx context.Context, t *sql.Tx, p Principal, v lockedTask) (string, string, string, error) {
	if v.status == "RECONCILING" || !isHarnessCancellation(v.input) {
		return "RECONCILING", "CANCEL_REQUESTED", "RECONCILING", nil
	}
	if v.status == "QUEUED" {
		const query = `SELECT EXISTS(SELECT 1 FROM task_runtime.claims
			WHERE (tenant,environment,employee,task_id)=($1,$2,$3,$4))`
		var ever bool
		if err := t.QueryRowContext(ctx, query, p.Tenant, p.Environment, p.Employee, v.taskID).Scan(&ever); err != nil {
			return "", "", "", Internal
		}
		if !ever {
			return "CANCELLED", "CANCELLED", "CANCELLED", nil
		}
	}
	return "CANCEL_REQUESTED", "CANCEL_REQUESTED", "RECONCILING", nil
}

// 只有明确使用现有 Harness 协调链路的任务，才允许用无领取历史证明未执行。
func isHarnessCancellation(in Input) bool {
	return (in.Kind == "OPEN_TASK" || in.Kind == "REQUIREMENT") && validMode(in.Mode)
}

func (s *Service) currentForWrite(ctx context.Context, t *sql.Tx, p Principal, v lockedTask, claim string, epoch int64, allowCancel bool) (storedClaim, error) {
	if v.input.Mode != "LOCAL" {
		return storedClaim{}, Conflict
	}
	c, e := s.currentClaim(ctx, t, p, v.taskID)
	if e != nil {
		if errors.Is(e, NotFound) {
			return c, Conflict
		}
		return c, e
	}
	if !claimMatches(p, v, c) || c.ID != claim || c.Epoch != epoch {
		return c, Conflict
	}
	if !liveTask(v) && !(allowCancel && v.status == "CANCEL_REQUESTED") {
		return c, Conflict
	}
	if e = authorityError(s.leases.CheckClaim(ctx, p, v.input, v.config)); e != nil {
		return c, e
	}
	if !allowCancel {
		if e = authorityError(s.authority.Confirm(ctx, p, v.config)); e != nil {
			return c, e
		}
	}
	now, e := clock(ctx, t)
	if e != nil {
		return c, e
	}
	if !now.Before(c.Expires) {
		return c, Conflict
	}
	return c, nil
}
func (s *Service) RecordEvent(ctx context.Context, p Principal, key, task, claim string, event ClaimEvent) (Task, error) {
	if !id(claim) || !id(event.ID) || event.Epoch < 1 || event.Epoch > maxEpoch || event.Sequence < 1 || event.Sequence > maxEpoch || (event.Type != "STARTED" && event.Type != "PROGRESS") || !validText(event.Summary, 4096) {
		return Task{}, Invalid
	}
	const action = "task.claim.event"
	d := digest(struct {
		Task, Claim string
		Event       ClaimEvent
	}{task, claim, event})
	t, v, replay, e := s.stateBegin(ctx, p, action, key, task, d)
	if e != nil {
		return Task{}, e
	}
	if replay != nil {
		return *replay, nil
	}
	defer t.Rollback()
	c, e := s.currentForWrite(ctx, t, p, v, claim, event.Epoch, false)
	if e != nil {
		return Task{}, e
	}
	if e = s.authorize(ctx, p, action, task); e != nil {
		return Task{}, e
	}
	now, e := clock(ctx, t)
	if e != nil {
		return Task{}, e
	}
	if !now.Before(c.Expires) {
		return Task{}, Conflict
	}
	// Same event id under a different transport key must still be deduplicated.
	var raw []byte
	var old string
	e = t.QueryRowContext(ctx, `SELECT request_digest,receipt FROM task_runtime.events WHERE tenant=$1 AND environment=$2 AND employee=$3 AND claim_id=$4 AND claim_event_id=$5`, p.Tenant, p.Environment, p.Employee, claim, event.ID).Scan(&old, &raw)
	if e == nil {
		if old != d {
			return Task{}, KeyConflict
		}
		var snap Task
		if json.Unmarshal(raw, &snap) != nil || snap.ID != task {
			return Task{}, Internal
		}
		snap, e = s.visibleSnapshot(ctx, p, snap)
		if e != nil {
			return Task{}, e
		}
		if e = saveStateReceipt(ctx, t, p, action, key, d, snap, now); e != nil {
			return Task{}, e
		}
		if e = commit(t); e != nil {
			return Task{}, e
		}
		return snap, nil
	}
	if !errors.Is(e, sql.ErrNoRows) {
		return Task{}, Internal
	}
	var previous int64
	if e = t.QueryRowContext(ctx, `SELECT COALESCE(max(claim_sequence),0) FROM task_runtime.events WHERE tenant=$1 AND environment=$2 AND employee=$3 AND claim_id=$4`, p.Tenant, p.Environment, p.Employee, claim).Scan(&previous); e != nil {
		return Task{}, Internal
	}
	// 领取内编号空间由集中判定核对，STARTED 固定 1、PROGRESS 从 2 起连续。
	if e = claimEventSequence(previous, event.Sequence, event.Type); e != nil {
		return Task{}, e
	}
	seq, e := updateState(ctx, t, p, v, "RUNNING", "EXECUTING", "RUNNING", nil, nil, now)
	if e != nil {
		return Task{}, e
	}
	snap, e := s.taskSnapshot(ctx, t, p, task)
	if e != nil {
		return Task{}, e
	}
	n, e := newID()
	if e != nil {
		return Task{}, Internal
	}
	if _, e = t.ExecContext(ctx, `INSERT INTO task_runtime.events(tenant,environment,employee,task_id,attempt_id,event_id,sequence,type,summary,occurred_at,claim_id,epoch,claim_event_id,claim_sequence,request_digest,receipt) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)`, p.Tenant, p.Environment, p.Employee, task, v.attempt, n, seq, event.Type, event.Summary, now, claim, event.Epoch, event.ID, event.Sequence, d, encode(snap)); e != nil {
		return Task{}, Internal
	}
	return s.finishState(ctx, t, p, action, key, d, task, now)
}
func (s *Service) Complete(ctx context.Context, p Principal, key, task, claim string, result Result) (Task, error) {
	if !id(claim) || !validResult(result) {
		return Task{}, Invalid
	}
	const action = "task.claim.complete"
	d := digest(struct {
		Task, Claim string
		Result      Result
	}{task, claim, result})
	t, v, replay, e := s.stateBegin(ctx, p, action, key, task, d)
	if e != nil {
		return Task{}, e
	}
	if replay != nil {
		return *replay, nil
	}
	defer t.Rollback()
	c, e := s.currentForWrite(ctx, t, p, v, claim, result.Epoch, true)
	if e != nil {
		return Task{}, e
	}
	proof, e := s.results.VerifyResult(ctx, p, binding(p, v, c.Claim), result)
	if e != nil {
		return Task{}, authorityError(e)
	}
	status, stage, opStatus := "RECONCILING", "RECONCILING", "RECONCILING"
	var evidence any
	var artifacts []Ref
	var failure *int64
	if proof.Verified {
		if !id(proof.Reference) || proof.Outcome != result.Outcome || digest(proof.Artifacts) != digest(result.Artifacts) || digest(proof.Failure) != digest(result.Failure) {
			return Task{}, PolicyDown
		}
		if e = authorityError(s.results.AuthorizeArtifacts(ctx, p, proof.Artifacts)); e != nil {
			return Task{}, e
		}
		status, stage, opStatus = proof.Outcome, proof.Outcome, proof.Outcome
		evidence = proof.Reference
		artifacts = proof.Artifacts
		failure = proof.Failure
	} else if proof.Reference != "" || proof.Outcome != "" || len(proof.Artifacts) > 0 || proof.Failure != nil {
		return Task{}, PolicyDown
	}
	if e = s.authorize(ctx, p, action, task); e != nil {
		return Task{}, e
	}
	if e = authorityError(s.leases.CheckClaim(ctx, p, v.input, v.config)); e != nil {
		return Task{}, e
	}
	now, e := clock(ctx, t)
	if e != nil {
		return Task{}, e
	}
	if !now.Before(c.Expires) {
		return Task{}, Conflict
	}
	if proof.Verified {
		// 独立接纳动作分别核对执行终止、真实调用、计量、现纪元与确切成果版本。
		if e = resultReportAdmission(ResultReportFacts{
			Outcome: result.Outcome, NonEmptyProof: id(proof.Reference),
			SixDigitFailure:     result.Failure != nil && validFailureCode(*result.Failure),
			ExecutionTerminated: proof.Verified, RealInvocation: proof.Verified,
			MeteringConfirmed: proof.Verified, CurrentEpoch: c.Epoch == result.Epoch,
			ExactArtifact: digest(proof.Artifacts) == digest(result.Artifacts),
			ReportOnly:    true, LeaseValid: true, SameKeyDigest: true,
		}); e != nil {
			return Task{}, e
		}
	}
	seq, e := updateState(ctx, t, p, v, status, stage, opStatus, failure, artifacts, now)
	if e != nil {
		return Task{}, e
	}
	if _, e = t.ExecContext(ctx, `INSERT INTO task_runtime.results(tenant,environment,employee,task_id,attempt_id,claim_id,epoch,request_digest,reported_result,outcome,evidence_ref,failure_code,created_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`, p.Tenant, p.Environment, p.Employee, task, v.attempt, claim, result.Epoch, d, encode(result), status, evidence, failure, now); e != nil {
		return Task{}, Internal
	}
	if proof.Verified {
		if _, e = t.ExecContext(ctx, `UPDATE task_runtime.claims SET retired_at=$1 WHERE tenant=$2 AND environment=$3 AND employee=$4 AND id=$5 AND retired_at IS NULL`, now, p.Tenant, p.Environment, p.Employee, claim); e != nil {
			return Task{}, Internal
		}
	}
	if e = internalEvent(ctx, t, p, v, seq, "STATE_CHANGED", status, now); e != nil {
		return Task{}, e
	}
	return s.finishState(ctx, t, p, action, key, d, task, now)
}
