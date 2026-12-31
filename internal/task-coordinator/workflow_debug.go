package taskcoordinator

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// DebugRequest 是调试受理的业务正文，不接受员工、用途、引擎、授权或摘要自报字段。
// 本次只接收锁定材料引用；不允许任意 URL 作为材料。输入由上游解码器拒绝重复键。
type DebugRequest struct {
	Workflow  string         `json:"workflow_id"`
	Version   string         `json:"version_id"`
	Inputs    map[string]any `json:"input_values"`
	Materials []Ref          `json:"material_refs"`
}

// DebugPlan 是在线权威准备的受限调试配置。必须与原员工、设备、通道及精确请求绑定。
// 期限和引擎持有者由权威决定；不能由调用方指定，也不能将正式发布配置当作调试配置。
type DebugPlan struct {
	Actor                            Principal
	RequestDigest, Workflow, Version string
	Purpose, Definition, Manifest    string
	EngineSubject, PolicyRevision    string
	ExpiresAt                        time.Time
}

// DebugAdmission 必须实现调试准入和受限计划准备：从 Definition 读取 DEBUG 投影，
// 在线核验员工、输入、材料、环境、资源及外部副作用限制。权限错误与不可用须区分。
// AuthorizeDebug 在首次受理和幂等重放前均调用；PrepareDebug 只为未受理命令准备计划。
type DebugAdmission interface {
	AuthorizeDebug(context.Context, Principal, Credentials, DebugRequest) error
	PrepareDebug(context.Context, Principal, Credentials, DebugRequest, string) (DebugPlan, error)
}

var debugUUID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

const debugConfigVersion = "workflow-debug-v1"

// AcceptWorkflowDebug 供受信 BFF 调试入口调用。复用任务域写事务与同一命令键空间，
// 不借用 OPEN 的 Harness 预检、正式审批或普通 Worker 授权；成功只表示受理，不是已派发。
func (s *Service) AcceptWorkflowDebug(ctx context.Context, p Principal, key string, in DebugRequest,
	credential Credentials, a DebugAdmission) (Accepted, error) {
	if s == nil || a == nil {
		return Accepted{}, PolicyDown
	}
	if !p.valid() || credential.Audience != taskBFFAudience || credential.Bearer == "" || credential.Delegation == "" {
		return Accepted{}, Unauthorized
	}
	in, requestDigest, err := normalizeDebug(p, key, in)
	if err != nil {
		return Accepted{}, err
	}
	// 在任何数据库存在性查询之前验当前作者权限；受理后也不缓存正向权限。
	if err := authorityError(a.AuthorizeDebug(ctx, p, credential, in)); err != nil {
		return Accepted{}, err
	}
	if _, verified, err := normalizeDebug(p, key, in); err != nil || verified != requestDigest {
		return Accepted{}, PolicyDown
	}
	prior, err := s.readDebugReplay(ctx, p, key)
	if err != nil {
		return Accepted{}, err
	}
	if prior != (debugReplay{}) {
		return s.authorizeDebugReplay(ctx, p, prior, requestDigest)
	}
	// 计划只读取权威，不产生受理副作用。并发首次请求可以各自准备，但只能提交一次。
	plan, prepareErr := a.PrepareDebug(ctx, p, credential, in, requestDigest)
	// 权限适配器只能读请求，不能替换最终写入的幂等材料。
	if _, verified, err := normalizeDebug(p, key, in); err != nil || verified != requestDigest {
		return Accepted{}, PolicyDown
	}
	return s.commitDebug(ctx, p, key, in, requestDigest, plan, prepareErr)
}

// commitDebug 只执行本地数据库操作；重放验权必须在释放事务和原键锁之后进行。
func (s *Service) commitDebug(ctx context.Context, p Principal, key string, in DebugRequest, request string,
	plan DebugPlan, prepareErr error) (Accepted, error) {
	tx, err := s.begin(ctx, p)
	if err != nil {
		return Accepted{}, err
	}
	defer tx.Rollback()
	// 与现有 task.create 串行化同一个原键；工作流摘要独立标记，不能重放为 OPEN 任务。
	lock := digest([]string{p.Tenant, p.Environment, p.Employee, "task.create", key})
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, lock); err != nil {
		return Accepted{}, Internal
	}
	prior, err := findDebugReplay(ctx, tx, p, key)
	if err != nil {
		return Accepted{}, err
	}
	// 锁内复查优先采用并发请求已提交的原回执，即使本次计划准备失败。
	if prior != (debugReplay{}) {
		if err = tx.Rollback(); err != nil {
			return Accepted{}, Internal
		}
		return s.authorizeDebugReplay(ctx, p, prior, request)
	}
	if prepareErr != nil {
		return Accepted{}, authorityError(prepareErr)
	}
	now, err := clock(ctx, tx)
	if err != nil {
		return Accepted{}, err
	}
	// 用实际提交事务的时钟检查许可，不能使用远端调用前的时间。
	if !plan.valid(p, in, request, now, s.ttl) {
		return Accepted{}, PolicyDown
	}
	// 任务、工作流专用快照、尝试、命令回执、审计和原派发全部在同一事务提交。
	return acceptDebugTx(ctx, tx, p, key, in, request, plan, now)
}

// normalizeDebug 生成独立于 OPEN 的命令摘要；缺省材料归一为空数组。
// JSON roundtrip 克隆输入，避免上游持有的 map 被修改后改变实际存入材料。
func normalizeDebug(p Principal, key string, in DebugRequest) (DebugRequest, string, error) {
	if !keyPattern.MatchString(key) || !debugUUID.MatchString(in.Workflow) || !debugUUID.MatchString(in.Version) ||
		in.Inputs == nil || len(in.Materials) > 100 {
		return DebugRequest{}, "", Invalid
	}
	if in.Materials == nil {
		in.Materials = []Ref{}
	}
	for _, r := range in.Materials {
		if !r.valid() {
			return DebugRequest{}, "", Invalid
		}
	}
	raw, err := json.Marshal(in)
	if err != nil || len(raw) > 1<<20 {
		return DebugRequest{}, "", Invalid
	}
	var copyIn DebugRequest
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber() // 不将大整数经 float64 舍入后写入快照。
	if err := decoder.Decode(&copyIn); err != nil || !normalizeDebugValues(copyIn.Inputs) {
		return DebugRequest{}, "", Invalid
	}
	// 指数展开后再检查大小，避免小请求被规范化为超大快照。
	if encoded, err := json.Marshal(copyIn); err != nil || len(encoded) > 1<<20 {
		return DebugRequest{}, "", Invalid
	}
	return copyIn, digest(struct {
		Kind  string
		Actor Principal
		Input DebugRequest
	}{debugConfigVersion, p, copyIn}), nil
}

// normalizeDebugValues 递归规范化数字，让同值 JSONB 读回与幂等摘要保持一致。
// 解码后的输入只包含 map、slice 和 JSON 原始值，递归不执行用户代码。
func normalizeDebugValues(v any) bool {
	switch x := v.(type) {
	case map[string]any:
		for k, item := range x {
			if n, ok := item.(json.Number); ok {
				n, err := debugDecimal(n)
				if err != nil {
					return false
				}
				x[k] = n
			} else if !normalizeDebugValues(item) {
				return false
			}
		}
	case []any:
		for i, item := range x {
			if n, ok := item.(json.Number); ok {
				n, err := debugDecimal(n)
				if err != nil {
					return false
				}
				x[i] = n
			} else if !normalizeDebugValues(item) {
				return false
			}
		}
	}
	return true
}

// debugDecimal 对齐 Definition 有限十进制规范，禁止指数放大与浮点舍入。
// 同一数值（如 1.00、1e0）在原键摘要和持久化快照中采用相同表示。
func debugDecimal(n json.Number) (json.Number, error) {
	s := n.String()
	sign := ""
	if strings.HasPrefix(s, "-") {
		sign, s = "-", s[1:]
	}
	exp := 0
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		x, err := strconv.Atoi(s[i+1:])
		if err != nil || x < -128 || x > 128 {
			return "", Invalid
		}
		exp, s = x, s[:i]
	}
	before, after, _ := strings.Cut(s, ".")
	digits := before + after
	if len(digits) > 384 {
		return "", Invalid
	}
	trim := strings.TrimLeft(digits, "0")
	if trim == "" {
		return "0", nil
	}
	point := len(before) + exp - (len(digits) - len(trim))
	trim = strings.TrimRight(trim, "0")
	if max(point, len(trim)+max(0, 1-point)) > 384 {
		return "", Invalid
	}
	switch {
	case point <= 0:
		return json.Number(sign + "0." + strings.Repeat("0", -point) + trim), nil
	case point >= len(trim):
		return json.Number(sign + trim + strings.Repeat("0", point-len(trim))), nil
	default:
		return json.Number(sign + trim[:point] + "." + trim[point:]), nil
	}
}

// valid 不接受错员工、错版本、正式用途、缺少摘要或超出服务期限的权威回复。
func (d DebugPlan) valid(p Principal, in DebugRequest, request string, now time.Time, ttl time.Duration) bool {
	return d.Actor == p && d.RequestDigest == request && d.Workflow == in.Workflow && d.Version == in.Version &&
		d.Purpose == "DEBUG" && digestPattern.MatchString(d.Definition) && digestPattern.MatchString(d.Manifest) &&
		id(d.EngineSubject) && id(d.PolicyRevision) && now.Before(d.ExpiresAt) && !d.ExpiresAt.After(now.Add(ttl))
}

// debugReplay 内部保存原回执；零值表示未登记，验权前禁止向调用方返回其内容。
// 任务命令和操作的标识在受理后不变，因此可以在事务外使用同一个回执验权。
type debugReplay struct {
	digest  string
	receipt Accepted
}

// readDebugReplay 在正常重放路径省掉后续计划准备；租户范围仍由事务设置。
func (s *Service) readDebugReplay(ctx context.Context, p Principal, key string) (debugReplay, error) {
	tx, err := s.begin(ctx, p)
	if err != nil {
		return debugReplay{}, err
	}
	defer tx.Rollback()
	return findDebugReplay(ctx, tx, p, key)
}

// findDebugReplay 只读一致的本地回执，不调用任务权限服务。
func findDebugReplay(ctx context.Context, tx *sql.Tx, p Principal, key string) (debugReplay, error) {
	var r debugReplay
	const q = `SELECT c.request_digest,o.id,o.task_id FROM task_runtime.commands c
		JOIN task_runtime.operations o ON (o.tenant,o.environment,o.employee,o.id)=
		(c.tenant,c.environment,c.employee,c.operation_id)
		WHERE (c.tenant,c.environment,c.employee,c.command_key)=($1,$2,$3,$4)`
	row := tx.QueryRowContext(ctx, q, p.Tenant, p.Environment, p.Employee, key)
	if err := row.Scan(&r.digest, &r.receipt.Operation, &r.receipt.Task); errors.Is(err, sql.ErrNoRows) {
		return debugReplay{}, nil
	} else if err != nil {
		return debugReplay{}, Internal
	}
	r.receipt.Status = "ACCEPTED"
	return r, nil
}

// authorizeDebugReplay 先验任务与操作可见性，再比较原摘要，避免暴露受限回执或冲突信息。
func (s *Service) authorizeDebugReplay(ctx context.Context, p Principal, prior debugReplay, request string) (
	Accepted, error) {
	if err := s.authorize(ctx, p, "task.read", prior.receipt.Task); err != nil {
		return Accepted{}, err
	}
	if err := s.authorize(ctx, p, "task.operation.read", prior.receipt.Operation); err != nil {
		return Accepted{}, err
	}
	if prior.digest != request {
		return Accepted{}, KeyConflict
	}
	return prior.receipt, nil
}

// recordDebugDispatch 复用唯一原派发登记入口；禁止生成第二套版本授权记录。
func recordDebugDispatch(ctx context.Context, tx *sql.Tx, p Principal, ids debugIDs, plan DebugPlan) error {
	d := originalDispatch{
		Tenant: p.Tenant, Environment: p.Environment, Employee: p.Employee,
		Grant: ids.grant, Task: ids.task, Attempt: ids.attempt, Subject: plan.EngineSubject,
		Workflow: plan.Workflow, Version: plan.Version, Purpose: "DEBUG",
		Definition: plan.Definition, Manifest: plan.Manifest, ExpiresAt: plan.ExpiresAt,
		Input: ids.snapshot, Deadline: plan.ExpiresAt,
	}
	if err := recordOriginalDispatch(ctx, tx, d); err != nil {
		return Internal
	}
	return nil
}
