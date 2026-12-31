package taskcoordinator

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Service is deliberately not a dispatcher. Acceptance and lease state do not
// prove a physical invocation was sent.
type Service struct {
	db                *sql.DB
	authority         Authority
	ttl               time.Duration
	leases            ClaimAuthority
	leaseTTL          time.Duration
	results           ResultAuthority
	origins           TaskLoginOriginRegistrar
	continuationPilot bool
}

// TaskLoginOriginRegistrar acknowledges a durable source binding using the
// same live task BFF credentials that authenticated the submit request.
type TaskLoginOriginRegistrar interface {
	RegisterTaskLoginOrigin(context.Context, Principal, Credentials, string) error
}

// WithTaskLoginOrigins returns a managed coordinator without mutating the
// original. Compose all managed routes from the returned coordinator.
func (s *Service) WithTaskLoginOrigins(a TaskLoginOriginRegistrar) (*Service, error) {
	if s == nil || a == nil {
		return nil, Invalid
	}
	managed := *s
	managed.origins = a
	return &managed, nil
}

func New(db *sql.DB, a Authority, ttl time.Duration) (*Service, error) {
	if db == nil || a == nil || ttl <= 0 || ttl > 15*time.Minute {
		return nil, Invalid
	}
	return &Service{db: db, authority: a, ttl: ttl}, nil
}
func authorityError(e error) error {
	if e == nil {
		return nil
	}
	var f Fault
	if errors.As(e, &f) {
		return f
	}
	return PolicyDown
}
func (s *Service) authorize(ctx context.Context, p Principal, action, object string) error {
	if !p.valid() {
		return Unauthorized
	}
	return authorityError(s.authority.Authorize(ctx, p, action, object))
}
func (s *Service) begin(ctx context.Context, p Principal) (*sql.Tx, error) {
	t, e := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if e != nil {
		return nil, Internal
	}
	if _, e = t.ExecContext(ctx, "SELECT set_config('control_plane.tenant_id',$1,true)", p.Tenant); e != nil {
		t.Rollback()
		return nil, Internal
	}
	return t, nil
}
func clock(ctx context.Context, t *sql.Tx) (time.Time, error) {
	var now time.Time
	if e := t.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&now); e != nil {
		return now, Internal
	}
	return now.UTC(), nil
}
func encode(v any) string {
	b, e := json.Marshal(v)
	if e != nil {
		panic(e)
	}
	return string(b)
}
func readError(e error) error {
	if errors.Is(e, sql.ErrNoRows) {
		return NotFound
	}
	return Internal
}
func commit(t *sql.Tx) error {
	if e := t.Commit(); e != nil {
		return Unknown
	}
	return nil
}
func (s *Service) resolveFacts(ctx context.Context, p Principal, r ResolutionInput) (ConfigFacts, error) {
	f, e := s.authority.Resolve(ctx, p, r)
	if e != nil {
		return ConfigFacts{}, authorityError(e)
	}
	if !validateFacts(p, r, f) {
		return ConfigFacts{}, PolicyDown
	}
	f.Resources, _ = normalizeSelections(f.Resources)
	return f, nil
}

func (s *Service) storeConfig(ctx context.Context, t *sql.Tx, p Principal, f ConfigFacts) (Config, error) {
	n, e := newID()
	if e != nil {
		return Config{}, Internal
	}
	now, e := clock(ctx, t)
	if e != nil {
		return Config{}, e
	}
	c := Config{Ref: Ref{ID: n, Version: "v1"}, ConfigFacts: f, Expires: now.Add(s.ttl).Truncate(time.Microsecond)}
	if f.HarnessPlan != nil {
		c.Ref.Version = "v2"
	}
	c.Ref.Digest = configDigest(p, c)
	_, e = t.ExecContext(ctx, `INSERT INTO task_runtime.configs(tenant,environment,employee,id,version_id,digest,device,lane,expires_at,profile) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, p.Tenant, p.Environment, p.Employee, c.Ref.ID, c.Ref.Version, c.Ref.Digest, p.Device, p.Lane, c.Expires, encode(c))
	if e != nil {
		return Config{}, Internal
	}
	return c, nil
}
func configDigest(p Principal, c Config) string {
	if (c.Ref.Version == "v2") != (c.HarnessPlan != nil) {
		return ""
	}
	c.Ref.Digest = ""
	if c.Ref.Version == "v2" {
		// Device remains enforced by the database binding. It is not shared with the Worker.
		return digest(struct {
			Domain  string
			Scope   [4]string
			Profile Config
		}{"harness-plan-config-v2", [4]string{p.Tenant, p.Environment, p.Employee, p.Lane}, c})
	}
	return digest(struct {
		Scope   Principal
		Profile Config
	}{p, c})
}
func (s *Service) Resolve(ctx context.Context, p Principal, r ResolutionInput) (Resolution, error) {
	if e := s.authorize(ctx, p, "runtime.configuration.resolve", r.Base.ID); e != nil {
		return Resolution{}, e
	}
	// DIFY needs a trusted template-node binding; this slice cannot supply one.
	if r.Engine == "DIFY" {
		return Resolution{}, PolicyDown
	}
	if r.Engine != "HARNESS" || !r.Base.valid() || !validMode(r.Mode) || (r.Project != nil && !id(*r.Project)) {
		return Resolution{}, Invalid
	}
	var e error
	r.Resources, e = normalizeSelections(r.Resources)
	if e != nil {
		return Resolution{}, e
	}
	f, e := s.resolveFacts(ctx, p, r)
	if e != nil {
		return Resolution{}, e
	}
	t, e := s.begin(ctx, p)
	if e != nil {
		return Resolution{}, e
	}
	defer t.Rollback()
	c, e := s.storeConfig(ctx, t, p, f)
	if e != nil {
		return Resolution{}, e
	}
	if e = commit(t); e != nil {
		return Resolution{}, e
	}
	return Resolution{c.Ref, c.Expires}, nil
}
func (s *Service) confirm(ctx context.Context, t *sql.Tx, p Principal, r Ref) (Config, error) {
	var c Config
	var raw []byte
	var device, lane string
	var expires time.Time
	e := t.QueryRowContext(ctx, `SELECT profile,device,lane,expires_at FROM task_runtime.configs WHERE tenant=$1 AND environment=$2 AND employee=$3 AND id=$4 AND version_id=$5 AND digest=$6`, p.Tenant, p.Environment, p.Employee, r.ID, r.Version, r.Digest).Scan(&raw, &device, &lane, &expires)
	if e != nil {
		return c, readError(e)
	}
	if device != p.Device || lane != p.Lane {
		return c, NotFound
	}
	if json.Unmarshal(raw, &c) != nil || c.Ref != r || configDigest(p, c) != r.Digest || !expires.Equal(c.Expires) {
		return c, Internal
	}
	now, e := clock(ctx, t)
	if e != nil {
		return c, e
	}
	if !now.Before(expires) {
		return c, Conflict
	}
	if e = authorityError(s.authority.Confirm(ctx, p, c)); e != nil {
		return c, e
	}
	now, e = clock(ctx, t)
	if e != nil {
		return c, e
	}
	if !now.Before(expires) {
		return c, Conflict
	}
	return c, nil
}

// ConfirmConfig is the CONFIRM phase only. EXECUTE is not enabled before claims exist.
func (s *Service) ConfirmConfig(ctx context.Context, p Principal, r Ref) (Config, error) {
	if e := s.authorize(ctx, p, "runtime.configuration.read", r.ID); e != nil {
		return Config{}, e
	}
	if !r.valid() {
		return Config{}, Invalid
	}
	t, e := s.begin(ctx, p)
	if e != nil {
		return Config{}, e
	}
	defer t.Rollback()
	return s.confirm(ctx, t, p, r)
}
func (s *Service) assess(ctx context.Context, p Principal, in Input, resolve ResolveForAssessment) (Assessment, error) {
	var resolved bool
	var profile ConfigFacts
	var resolveErr error
	a, e := s.authority.Assess(ctx, p, in, func() (ConfigFacts, error) {
		if !resolved {
			profile, resolveErr = resolve()
			resolved = true
		}
		return profile, resolveErr
	})
	if e != nil {
		return a, authorityError(e)
	}
	if !validAssessment(a) || (allowed(a, in.Mode) && (!resolved || resolveErr != nil)) {
		return a, PolicyDown
	}
	return a, nil
}

// WithContinuationPilot 只为隔离联验复制服务，默认受管入口不开放续改。
// 试点仍要求当前任务授权和成果权威；不使用本地缓存代替验权。
func (s *Service) WithContinuationPilot() (*Service, error) {
	if s == nil || s.results == nil || s.leases == nil {
		return nil, Invalid
	}
	pilot := *s
	pilot.continuationPilot = true
	return &pilot, nil
}

// checkContinuation 在预览、首次受理和原键查证时均核对确切版本。
// 首次写入在事务内锁父任务；只读取其历史，不修改已终结的状态。
func (s *Service) checkContinuation(ctx context.Context, p Principal, in Input, c *Continuation,
	tx *sql.Tx) error {
	if !s.continuationPilot || s.results == nil {
		return PolicyDown
	}
	if !id(c.Parent) || len(c.Artifacts) == 0 || len(c.Artifacts) > 100 {
		return Invalid
	}
	if err := s.authorize(ctx, p, actionTaskContinue, c.Parent); err != nil {
		return err
	}
	if err := s.authorize(ctx, p, actionTaskRead, c.Parent); err != nil {
		return err
	}
	if tx == nil {
		var err error
		tx, err = s.begin(ctx, p)
		if err != nil {
			return err
		}
		defer tx.Rollback()
	}
	if _, err := s.lockOwnedTask(ctx, tx, p, c.Parent); err != nil {
		return err
	}
	parent, err := s.taskSnapshot(ctx, tx, p, c.Parent)
	if err != nil {
		return err
	}
	if !terminal(parent.Status) || parent.Kind != in.Kind || digest(parent.Project) != digest(project(in.Project)) {
		return Conflict
	}
	// 仅接受父任务已接纳的引用，不能以逻辑成果的最新版本替换。
	accepted := map[Ref]bool{}
	for _, r := range parent.Artifacts {
		accepted[r] = true
	}
	for _, r := range c.Artifacts {
		if !r.valid() || !accepted[r] {
			return Conflict
		}
		delete(accepted, r)
	}
	return authorityError(s.results.AuthorizeArtifacts(ctx, p, c.Artifacts))
}

func (s *Service) Preview(ctx context.Context, p Principal, in Input) (Preview, error) {
	return s.preview(ctx, p, in, nil)
}

func (s *Service) preview(ctx context.Context, p Principal, in Input, cont *Continuation) (Preview, error) {
	if cont != nil {
		if err := s.checkContinuation(ctx, p, in, cont, nil); err != nil {
			return Preview{}, err
		}
	}
	if e := s.authorize(ctx, p, "task.preview", in.Project); e != nil {
		return Preview{}, e
	}
	in, e := normalize(in)
	if e != nil {
		return Preview{}, e
	}
	var facts ConfigFacts
	a, e := s.assess(ctx, p, in, func() (ConfigFacts, error) {
		if err := s.authorize(ctx, p, "runtime.configuration.resolve", in.Base.ID); err != nil {
			return ConfigFacts{}, err
		}
		var err error
		facts, err = s.resolveFacts(ctx, p, resolution(in))
		return facts, err
	})
	if e != nil {
		return Preview{}, e
	}
	t, e := s.begin(ctx, p)
	if e != nil {
		return Preview{}, e
	}
	defer t.Rollback()
	now, e := clock(ctx, t)
	if e != nil {
		return Preview{}, e
	}
	v := Preview{Input: in, InputDigest: digest(in), Assessment: a, Continuation: cont,
		Expires: now.Add(s.ttl).Truncate(time.Microsecond)}
	var ci, cv, cd any
	if allowed(a, in.Mode) {
		c, e := s.storeConfig(ctx, t, p, facts)
		if e != nil {
			return Preview{}, e
		}
		v.Effective = &c.Ref
		v.Expires = c.Expires
		ci, cv, cd = c.Ref.ID, c.Ref.Version, c.Ref.Digest
	} else {
		v.Modes = []string{}
	}
	v.Digest = previewDigest(p, v)
	_, e = t.ExecContext(ctx, `INSERT INTO task_runtime.previews(tenant,environment,employee,digest,device,lane,expires_at,input_digest,config_id,config_version,config_digest,body) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) ON CONFLICT DO NOTHING`, p.Tenant, p.Environment, p.Employee, v.Digest, p.Device, p.Lane, v.Expires, v.InputDigest, ci, cv, cd, encode(v))
	if e != nil {
		return Preview{}, Internal
	}
	if e = commit(t); e != nil {
		return Preview{}, e
	}
	return v, nil
}
func previewDigest(p Principal, v Preview) string {
	v.Digest = ""
	return digest(struct {
		Scope   Principal
		Preview Preview
	}{p, v})
}
func (s *Service) Start(ctx context.Context, p Principal, key string, sub Submit) (Accepted, error) {
	return s.start(ctx, p, key, sub, Credentials{})
}

func (s *Service) start(ctx context.Context, p Principal, key string, sub Submit, credential Credentials) (Accepted, error) {
	return s.accept(ctx, p, key, sub, credential, nil)
}

// 续改独立命令空间绑定父任务和原键，普通新建继续使用既有键与摘要。
func (s *Service) accept(ctx context.Context, p Principal, key string, sub Submit,
	credential Credentials, cont *Continuation) (Accepted, error) {
	if e := s.authorize(ctx, p, "task.create", sub.Input.Project); e != nil {
		return Accepted{}, e
	}
	if !keyPattern.MatchString(key) || !digestPattern.MatchString(sub.PreviewDigest) {
		return Accepted{}, Invalid
	}
	in, e := normalize(sub.Input)
	if e != nil {
		return Accepted{}, e
	}
	sub.Input = in
	d, action := digest(sub), "task.create"
	if cont != nil {
		if !s.continuationPilot || !id(cont.Parent) {
			return Accepted{}, Invalid
		}
		action = actionTaskContinue
		key = digest([]string{action, cont.Parent, key})
		d = digest([]any{sub, cont})
	}
	t, e := s.begin(ctx, p)
	if e != nil {
		return Accepted{}, e
	}
	defer t.Rollback()
	// Serialize same command across independent connections. Hash collisions only
	// cause extra serialization, not identity equivalence. All reads use the full key.
	lock := digest([]string{p.Tenant, p.Environment, p.Employee, action, key})
	if _, e = t.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, lock); e != nil {
		return Accepted{}, Internal
	}
	var old string
	var receipt Accepted
	// 普通受理重放返回首次排队回执，不随任务当前状态变化。
	receipt.Status = statusQueued
	e = t.QueryRowContext(ctx, `SELECT c.request_digest,o.id,o.task_id FROM task_runtime.commands c JOIN task_runtime.operations o ON (o.tenant,o.environment,o.employee,o.id)=(c.tenant,c.environment,c.employee,c.operation_id) WHERE c.tenant=$1 AND c.environment=$2 AND c.employee=$3 AND c.command_key=$4`, p.Tenant, p.Environment, p.Employee, key).Scan(&old, &receipt.Operation, &receipt.Task)
	if e == nil {
		if e = s.authorize(ctx, p, actionTaskRead, receipt.Task); e != nil {
			return Accepted{}, e
		}
		if e = s.authorize(ctx, p, actionOperationRead, receipt.Operation); e != nil {
			return Accepted{}, e
		}
		if old != d {
			return Accepted{}, KeyConflict
		}
		if cont != nil {
			if e = s.checkContinuation(ctx, p, in, cont, t); e != nil {
				return Accepted{}, e
			}
		}
		return receipt, nil
	}
	if !errors.Is(e, sql.ErrNoRows) {
		return Accepted{}, Internal
	}
	return s.acceptPreview(ctx, p, t, admission{key, d, action, sub, credential, cont})
}

// admission 只在原键查证确认没有历史回执后进入首次受理。
type admission struct {
	key, digest, action string
	sub                 Submit
	credential          Credentials
	continuation        *Continuation
}

func (s *Service) acceptPreview(ctx context.Context, p Principal, t *sql.Tx, cmd admission) (Accepted, error) {
	sub, in, cont := cmd.sub, cmd.sub.Input, cmd.continuation
	// 原键与预览分别串行化，防止换键重复消费同一预览。
	var e error
	previewLock := digest([]string{p.Tenant, p.Environment, p.Employee, "preview", sub.PreviewDigest})
	if _, e = t.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, previewLock); e != nil {
		return Accepted{}, Internal
	}
	var raw []byte
	var device, lane, inputDigest string
	var expires time.Time
	var consumed bool
	e = t.QueryRowContext(ctx, `SELECT body,device,lane,expires_at,input_digest FROM task_runtime.previews WHERE tenant=$1 AND environment=$2 AND employee=$3 AND digest=$4`, p.Tenant, p.Environment, p.Employee, sub.PreviewDigest).Scan(&raw, &device, &lane, &expires, &inputDigest)
	if e != nil {
		if errors.Is(e, sql.ErrNoRows) {
			return Accepted{}, Conflict
		}
		return Accepted{}, Internal
	}
	var v Preview
	if json.Unmarshal(raw, &v) != nil || previewDigest(p, v) != v.Digest || v.Digest != sub.PreviewDigest ||
		device != p.Device || lane != p.Lane || inputDigest != digest(in) || v.InputDigest != inputDigest ||
		digest(v.Input) != inputDigest || !expires.Equal(v.Expires) || digest(v.Continuation) != digest(cont) ||
		v.Effective == nil || !allowed(v.Assessment, in.Mode) {
		return Accepted{}, Conflict
	}
	if e = t.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM task_runtime.tasks WHERE tenant=$1 AND environment=$2 AND employee=$3 AND preview_digest=$4)`, p.Tenant, p.Environment, p.Employee, v.Digest).Scan(&consumed); e != nil {
		return Accepted{}, Internal
	}
	if consumed {
		return Accepted{}, Conflict
	}
	return s.confirmAdmission(ctx, p, t, cmd, v)
}

// 重新核对当前配置、预算与来源权限，不用预览结果代替执行许可。
func (s *Service) confirmAdmission(ctx context.Context, p Principal, t *sql.Tx, cmd admission,
	v Preview) (Accepted, error) {
	in, cont, expires := cmd.sub.Input, cmd.continuation, v.Expires
	now, e := clock(ctx, t)
	if e != nil {
		return Accepted{}, e
	}
	if !now.Before(expires) {
		return Accepted{}, Conflict
	}
	var c Config
	a, e := s.assess(ctx, p, in, func() (ConfigFacts, error) {
		if err := s.authorize(ctx, p, "runtime.configuration.read", v.Effective.ID); err != nil {
			return ConfigFacts{}, err
		}
		var err error
		c, err = s.confirm(ctx, t, p, *v.Effective)
		if err != nil {
			return ConfigFacts{}, err
		}
		if !validateFacts(p, resolution(in), c.ConfigFacts) {
			return ConfigFacts{}, Conflict
		}
		return c.ConfigFacts, nil
	})
	if e != nil {
		return Accepted{}, e
	}
	if !allowed(a, in.Mode) {
		return Accepted{}, Conflict
	}
	if e = s.authorize(ctx, p, "task.create", in.Project); e != nil {
		return Accepted{}, e
	}
	now, e = clock(ctx, t)
	if e != nil {
		return Accepted{}, e
	}
	if !now.Before(expires) {
		return Accepted{}, Conflict
	}
	if cont != nil {
		// 同一事务中的预览已绑定父任务和原 Ref；写入前再次在线验权。
		if e = s.checkContinuation(ctx, p, in, cont, t); e != nil {
			return Accepted{}, e
		}
	}
	return s.commitAdmission(ctx, p, t, cmd, v, c, now)
}

func (s *Service) commitAdmission(ctx context.Context, p Principal, t *sql.Tx, cmd admission,
	v Preview, c Config, now time.Time) (Accepted, error) {
	in, expires, credential := cmd.sub.Input, v.Expires, cmd.credential
	key, d, action := cmd.key, cmd.digest, cmd.action
	task, e := newID()
	if e != nil {
		return Accepted{}, Internal
	}
	attempt, e := newID()
	if e != nil {
		return Accepted{}, Internal
	}
	op, e := newID()
	if e != nil {
		return Accepted{}, Internal
	}
	// 根任务、首个尝试、操作、原键及审计意图一次提交；父子关系由预览外键定位。
	statements := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO task_runtime.tasks(tenant,environment,employee,id,preview_digest,device,lane,input,status,stage,updated_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,'QUEUED','ACCEPTED',$9)`, []any{p.Tenant, p.Environment, p.Employee, task, v.Digest, p.Device, p.Lane, encode(in), now}},
		{`INSERT INTO task_runtime.attempts(tenant,environment,employee,id,task_id,config_id,config_version,config_digest,ordinal) VALUES($1,$2,$3,$4,$5,$6,$7,$8,1)`, []any{p.Tenant, p.Environment, p.Employee, attempt, task, c.Ref.ID, c.Ref.Version, c.Ref.Digest}},
		{`INSERT INTO task_runtime.operations(tenant,environment,employee,id,task_id,attempt_id,status,updated_at) VALUES($1,$2,$3,$4,$5,$6,'QUEUED',$7)`, []any{p.Tenant, p.Environment, p.Employee, op, task, attempt, now}},
		{`INSERT INTO task_runtime.commands(tenant,environment,employee,command_key,request_digest,operation_id) VALUES($1,$2,$3,$4,$5,$6)`, []any{p.Tenant, p.Environment, p.Employee, key, d, op}},
		{`INSERT INTO task_runtime.audit_outbox(tenant,environment,employee,operation_id,
			action,request_digest,created_at) VALUES($1,$2,$3,$4,$5,$6,$7)`,
			[]any{p.Tenant, p.Environment, p.Employee, op, action, d, now}},
	}
	for _, q := range statements {
		if _, e = t.ExecContext(ctx, q.q, q.args...); e != nil {
			return Accepted{}, Internal
		}
	}
	if in.Mode == "BACKGROUND" && s.origins != nil {
		if credential.Audience != taskBFFAudience || credential.Bearer == "" || credential.Delegation == "" {
			return Accepted{}, Unauthorized
		}
		// Identity commits first. A lost acknowledgment or local rollback can
		// leave an unused origin but never a visible task without an origin.
		if e = s.origins.RegisterTaskLoginOrigin(ctx, p, credential, task); e != nil {
			return Accepted{}, authorityError(e)
		}
		if now, e = clock(ctx, t); e != nil {
			return Accepted{}, e
		}
		if !now.Before(expires) || !now.Before(c.Expires) {
			return Accepted{}, Conflict
		}
	}
	if e = commit(t); e != nil {
		return Accepted{}, e
	}
	// 首次受理与原键重放共用公开状态；内部阶段仍保留 ACCEPTED。
	return Accepted{op, "QUEUED", task}, nil
}
func (s *Service) GetOperation(ctx context.Context, p Principal, op string) (Operation, error) {
	if !id(op) {
		return Operation{}, Invalid
	}
	// getTaskOperation 用独立读权先验后读，不凭地址、提交凭据或原键授读。
	if e := s.authorize(ctx, p, actionOperationRead, op); e != nil {
		return Operation{}, e
	}
	t, e := s.begin(ctx, p)
	if e != nil {
		return Operation{}, e
	}
	defer t.Rollback()
	var o Operation
	e = t.QueryRowContext(ctx, `SELECT id,task_id,status,failure_code,updated_at FROM task_runtime.operations WHERE tenant=$1 AND environment=$2 AND employee=$3 AND id=$4`, p.Tenant, p.Environment, p.Employee, op).Scan(&o.ID, &o.Task, &o.Status, &o.Failure, &o.Updated)
	if e != nil {
		return Operation{}, readError(e)
	}
	if e = s.authorize(ctx, p, actionTaskRead, o.Task); e != nil {
		return Operation{}, e
	}
	return o, nil
}
func (s *Service) GetTask(ctx context.Context, p Principal, task string) (Task, error) {
	if !id(task) {
		return Task{}, Invalid
	}
	if e := s.authorize(ctx, p, "task.read", task); e != nil {
		return Task{}, e
	}
	t, e := s.begin(ctx, p)
	if e != nil {
		return Task{}, e
	}
	defer t.Rollback()
	v, e := s.taskSnapshot(ctx, t, p, task)
	if e != nil {
		return Task{}, e
	}
	return s.visibleSnapshot(ctx, p, v)
}

func (s *Service) taskSnapshot(ctx context.Context, t *sql.Tx, p Principal, task string) (Task, error) {
	var v Task
	var raw, artifacts []byte
	// Keep the acceptance-only migration readable until the results slice is enabled.
	e := t.QueryRowContext(ctx, `SELECT t.id,t.input,t.status,t.stage,t.snapshot_sequence,t.updated_at,a.id,a.config_id,a.config_version,a.config_digest,o.id,COALESCE(to_jsonb(t)->'artifact_refs','[]'::jsonb) FROM task_runtime.tasks t JOIN task_runtime.attempts a ON (a.tenant,a.environment,a.employee,a.task_id)=(t.tenant,t.environment,t.employee,t.id) JOIN task_runtime.operations o ON (o.tenant,o.environment,o.employee,o.task_id,o.attempt_id)=(a.tenant,a.environment,a.employee,a.task_id,a.id) WHERE t.tenant=$1 AND t.environment=$2 AND t.employee=$3 AND t.id=$4 ORDER BY a.ordinal DESC LIMIT 1`, p.Tenant, p.Environment, p.Employee, task).Scan(&v.ID, &raw, &v.Status, &v.Stage, &v.Sequence, &v.Updated, &v.Attempt, &v.Config.ID, &v.Config.Version, &v.Config.Digest, &v.Operation, &artifacts)
	if e != nil {
		return Task{}, readError(e)
	}
	var in Input
	if json.Unmarshal(raw, &in) != nil {
		return Task{}, Internal
	}
	v.Kind = in.Kind
	v.Project = project(in.Project)
	v.Mode = in.Mode
	v.Materials = in.Materials
	if json.Unmarshal(artifacts, &v.Artifacts) != nil || v.Artifacts == nil {
		return Task{}, Internal
	}
	v.Actions = []string{}
	v.Profile = "MODEL"
	// 工作流内部快照不是模型配置；保持既有任务读取能力的模板节点投影。
	if v.Kind == "WORKFLOW" && v.Config.Version == debugConfigVersion {
		v.Profile = "TEMPLATE_NODES"
	}
	return v, nil
}
