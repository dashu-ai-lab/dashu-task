package taskcoordinator

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Workload result verification cannot reuse a desktop identity adapter. It
// verifies exact old binding, trusted terminal/fence evidence, registered
// asynchronous failure code and artifact authorization for the actual worker.
type WorkerResultAuthority interface {
	VerifyWorkerResult(context.Context, WorkerPrincipal, WorkerBinding, Result) (ResultEvidence, error)
	AuthorizeWorkerArtifacts(context.Context, WorkerPrincipal, WorkerTaskScope, []Ref) error
}

func NewWorkerServiceWithResults(s *Service, a WorkerAuthority, ttl time.Duration, r WorkerResultAuthority) (*WorkerService, error) {
	w, e := NewWorkerService(s, a, ttl)
	if e != nil {
		return nil, e
	}
	if r == nil {
		return nil, Invalid
	}
	w.results = r
	return w, nil
}

// NewBackgroundModelExecutionWorker 显式装配单模型后台执行，不改变协调试点的动作范围。
// 回写仍须精确动作及任务授权；终态还须独立的工作负载证据和成果授权。
// 复用协调器的发布确认端口，防止领取与回写使用不同的版本事实来源。
func NewBackgroundModelExecutionWorker(
	s *Service, source BackgroundDispatchSource, evidence BackgroundClaimEvidence,
	input InputAuthority, ttl time.Duration, results WorkerResultAuthority,
) (*WorkerService, error) {
	if s == nil || s.authority == nil || s.results == nil || source == nil || evidence == nil || input == nil {
		return nil, Invalid
	}
	policy := newBackgroundModelPolicy(source, evidence, input, s.authority)
	policy.execution = true
	return NewWorkerServiceWithResults(s, policy, ttl, results)
}

func (s *WorkerService) visible(ctx context.Context, w WorkerPrincipal, p Principal, v lockedTask, snap Task) (Task, error) {
	if len(snap.Artifacts) > 0 {
		if e := authorityError(s.results.AuthorizeWorkerArtifacts(ctx, w, WorkerTaskScope{p, v.taskID, v.attempt, v.input, v.config}, snap.Artifacts)); e != nil {
			return Task{}, e
		}
	}
	return snap, nil
}
func (s *WorkerService) stateBegin(ctx context.Context, w WorkerPrincipal, action, key, task, claim string, epoch int64, d string) (*sql.Tx, Principal, lockedTask, storedClaim, *Task, error) {
	if s.results == nil {
		return nil, Principal{}, lockedTask{}, storedClaim{}, nil, PolicyDown
	}
	if !keyPattern.MatchString(key) || !id(task) || !id(claim) || epoch < 1 || epoch > maxEpoch {
		return nil, Principal{}, lockedTask{}, storedClaim{}, nil, Invalid
	}
	if e := s.authorize(ctx, w, action); e != nil {
		return nil, Principal{}, lockedTask{}, storedClaim{}, nil, e
	}
	t, e := s.task.begin(ctx, workerScope(w))
	if e != nil {
		return nil, Principal{}, lockedTask{}, storedClaim{}, nil, e
	}
	ok := false
	defer func() {
		if !ok {
			t.Rollback()
		}
	}()
	if e = workerLock(ctx, t, w, action, key); e != nil {
		return nil, Principal{}, lockedTask{}, storedClaim{}, nil, e
	}
	if old, found, e := s.replay(ctx, t, w, action, key, d); found || e != nil {
		if e != nil {
			return nil, Principal{}, lockedTask{}, storedClaim{}, nil, e
		}
		var snap Task
		if old.employee == nil || old.task == nil || old.attempt == nil || json.Unmarshal(old.raw, &snap) != nil || snap.ID != *old.task || snap.Attempt != *old.attempt {
			return nil, Principal{}, lockedTask{}, storedClaim{}, nil, Internal
		}
		p, v, e := s.lockOwner(ctx, t, w, *old.task, *old.employee)
		if e != nil {
			return nil, p, v, storedClaim{}, nil, e
		}
		snap, e = s.visible(ctx, w, p, v, snap)
		if e != nil {
			return nil, p, v, storedClaim{}, nil, e
		}
		return nil, p, v, storedClaim{}, &snap, nil
	}
	p, v, c, e := s.current(ctx, t, w, task, claim, action)
	if e != nil {
		return nil, p, v, c, nil, e
	}
	if c.Epoch != epoch {
		return nil, p, v, c, nil, Conflict
	}
	ok = true
	return t, p, v, c, nil, nil
}
func (s *WorkerService) finish(ctx context.Context, t *sql.Tx, w WorkerPrincipal, p Principal, v lockedTask, c Claim, action, key, d string, now time.Time) (Task, error) {
	snap, e := s.task.taskSnapshot(ctx, t, p, v.taskID)
	if e != nil {
		return Task{}, e
	}
	snap, e = s.visible(ctx, w, p, v, snap)
	if e != nil {
		return Task{}, e
	}
	if e = writeWorkerReceipt(ctx, t, w, action, key, d, p, &c, snap, now); e != nil {
		return Task{}, e
	}
	if e = commit(t); e != nil {
		return Task{}, e
	}
	return snap, nil
}
func (s *WorkerService) RecordEvent(ctx context.Context, w WorkerPrincipal, key, task, claim string, event ClaimEvent) (Task, error) {
	if !id(event.ID) || event.Sequence < 1 || event.Sequence > maxEpoch || (event.Type != "STARTED" && event.Type != "PROGRESS") || !validText(event.Summary, 4096) {
		return Task{}, Invalid
	}
	const action = workerEventAction
	d := digest(struct {
		Task, Claim string
		Event       ClaimEvent
	}{task, claim, event})
	t, p, v, c, replay, e := s.stateBegin(ctx, w, action, key, task, claim, event.Epoch, d)
	if e != nil {
		return Task{}, e
	}
	if replay != nil {
		return *replay, nil
	}
	defer t.Rollback()
	now, e := clock(ctx, t)
	if e != nil {
		return Task{}, e
	}
	if !now.Before(c.Expires) {
		return Task{}, Conflict
	}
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
		snap, e = s.visible(ctx, w, p, v, snap)
		if e != nil {
			return Task{}, e
		}
		if e = writeWorkerReceipt(ctx, t, w, action, key, d, p, &c.Claim, snap, now); e != nil {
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
	// Worker 与本机领取共用同一领取内编号空间判定，不跨领取复用序号。
	if e = claimEventSequence(previous, event.Sequence, event.Type); e != nil {
		return Task{}, e
	}
	seq, e := updateState(ctx, t, p, v, "RUNNING", "EXECUTING", "RUNNING", nil, nil, now)
	if e != nil {
		return Task{}, e
	}
	snap, e := s.task.taskSnapshot(ctx, t, p, task)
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
	return s.finish(ctx, t, w, p, v, c.Claim, action, key, d, now)
}
func (s *WorkerService) Complete(ctx context.Context, w WorkerPrincipal, key, task, claim string, result Result) (Task, error) {
	if !validResult(result) {
		return Task{}, Invalid
	}
	const action = workerCompleteAction
	d := digest(struct {
		Task, Claim string
		Result      Result
	}{task, claim, result})
	t, p, v, c, replay, e := s.stateBegin(ctx, w, action, key, task, claim, result.Epoch, d)
	if e != nil {
		return Task{}, e
	}
	if replay != nil {
		return *replay, nil
	}
	defer t.Rollback()
	proof, e := s.results.VerifyWorkerResult(ctx, w, workerBinding(w, p, v, c.Claim), result)
	if e != nil {
		return Task{}, authorityError(e)
	}
	status := "RECONCILING"
	var evidence any
	var artifacts []Ref
	var failure *int64
	if proof.Verified {
		if !id(proof.Reference) || proof.Outcome != result.Outcome || digest(proof.Artifacts) != digest(result.Artifacts) || digest(proof.Failure) != digest(result.Failure) {
			return Task{}, PolicyDown
		}
		if e = authorityError(s.results.AuthorizeWorkerArtifacts(ctx, w, WorkerTaskScope{p, v.taskID, v.attempt, v.input, v.config}, proof.Artifacts)); e != nil {
			return Task{}, e
		}
		status = proof.Outcome
		evidence = proof.Reference
		artifacts = proof.Artifacts
		failure = proof.Failure
	} else if proof.Reference != "" || proof.Outcome != "" || len(proof.Artifacts) > 0 || proof.Failure != nil {
		return Task{}, PolicyDown
	}
	if e = s.authorize(ctx, w, action); e != nil {
		return Task{}, e
	}
	if e = s.permit(ctx, w, p, v, action); e != nil {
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
		// Worker 接纳同样只核对权威事实，不把客户端 Ref 或结果状态当证据。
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
	seq, e := updateState(ctx, t, p, v, status, status, status, failure, artifacts, now)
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
	return s.finish(ctx, t, w, p, v, c.Claim, action, key, d, now)
}
