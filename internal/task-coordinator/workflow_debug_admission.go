package taskcoordinator

import (
	"context"
	"time"

	auth "github.com/dashu-ai-lab/dashu-task/internal/task-authorization"
)

// DebugDependency 是 Definition 调试投影的确切资源动作，不含 DSL、运行凭据或地址。
type DebugDependency struct {
	Resource  string `json:"resource_id"`
	Version   string `json:"version"`
	Action    string `json:"action"`
	Interface string `json:"interface_digest,omitempty"`
	Artifact  string `json:"artifact_digest,omitempty"`
}

// DebugVersion 是确切 DEBUG 版本的最小权威读回，不承载任何权限放行结果。
type DebugVersion struct {
	Workflow       string    `json:"workflow_id"`
	ID             string    `json:"version_id"`
	Number         int64     `json:"version_no,string"`
	Revision       int64     `json:"source_revision,string"`
	Purpose        string    `json:"purpose"`
	Digest         string    `json:"definition_digest"`
	ManifestDigest string    `json:"manifest_digest"`
	Created        time.Time `json:"created_at"`
}

type DebugVersionProjection struct {
	Version      DebugVersion      `json:"version"`
	Dependencies []DebugDependency `json:"dependency_manifest"`
}

// DebugVersionReader 使用原 BFF 凭据交换专用 Definition 受众的原员工委托，
// 只读确切 DEBUG 版本。不能把普通服务级查询或 Engine 运行态读取替代此分支。
type DebugVersionReader interface {
	ReadDebugVersion(context.Context, Principal, Credentials, string, string) (DebugVersionProjection, error)
}

// DebugAccessPolicy 在线复核作者与资源/材料动作、调试环境、输入限制及副作用策略。
// 与读取版本分离，避免把 Definition 对版本的可见性误当作任务执行许可。
type DebugAccessPolicy interface {
	AuthorizeDebugRequest(context.Context, Principal, Credentials, DebugRequest) error
	PermitDebug(context.Context, Principal, Credentials, DebugRequest, DebugVersionProjection, string) (
		DebugPermit, error)
}

// DebugPermit 必须回显本次检查的范围、请求和双摘要，不能复用其他版本的许可。
// 还需给出实际引擎主体和期限；不允许调用方选择执行工作负载。
type DebugPermit struct {
	Actor                               Principal
	RequestDigest, Definition, Manifest string
	EngineSubject, PolicyRevision       string
	ExpiresAt                           time.Time
}

// DebugResourceVersions 是资源事实所有者的只读端口，只检查个人范围内确切版本状态及可证实的制品摘要。
// 不带员工或工具动作，因为它不授予权限；PermitDebug 必须另行验证主体、环境、动作及接口摘要。
type DebugResourceVersions interface {
	CheckWorkflowVersion(context.Context, string, string, string, string) (bool, error)
}

// VersionDebugAdmission 组合多个独立权威，不自行生成策略修订或权限。
// 原员工凭据只在当前请求内使用，既不存入计划，也不存入原派发。
type VersionDebugAdmission struct {
	versions  DebugVersionReader
	policy    DebugAccessPolicy
	materials *auth.Admission
	resources DebugResourceVersions
}

// NewVersionDebugAdmission 强制注入源系统材料和资源事实端口；对象策略和执行许可仍独立确认。
func NewVersionDebugAdmission(v DebugVersionReader, p DebugAccessPolicy, m TaskMaterialSource,
	r DebugResourceVersions) (*VersionDebugAdmission, error) {
	if v == nil || p == nil || m == nil || r == nil {
		return nil, Invalid
	}
	materials, err := auth.NewAdmission(materialFactsAdapter{source: m})
	if err != nil {
		return nil, Invalid
	}
	return &VersionDebugAdmission{versions: v, policy: p, materials: materials, resources: r}, nil
}

func (a *VersionDebugAdmission) AuthorizeDebug(ctx context.Context, p Principal, c Credentials, in DebugRequest) error {
	return a.policy.AuthorizeDebugRequest(ctx, p, c, in)
}

// PrepareDebug 先读不可变投影，再对相同投影进行权限判定；任何不一致拒绝生成计划。
// 它不创建任务或签发派发授权；这些动作只由受理写事务完成。
func (a *VersionDebugAdmission) PrepareDebug(ctx context.Context, p Principal, c Credentials, in DebugRequest,
	request string) (DebugPlan, error) {
	v, err := a.versions.ReadDebugVersion(ctx, p, c, in.Workflow, in.Version)
	if err != nil {
		return DebugPlan{}, authorityError(err)
	}
	if !v.valid(in.Workflow, in.Version) {
		return DebugPlan{}, PolicyDown
	}
	permit, err := a.policy.PermitDebug(ctx, p, c, in, v, request)
	if err != nil {
		return DebugPlan{}, authorityError(err)
	}
	if !v.valid(in.Workflow, in.Version) || permit.Actor != p || permit.RequestDigest != request ||
		permit.Definition != v.Version.Digest ||
		permit.Manifest != v.Version.ManifestDigest {
		return DebugPlan{}, PolicyDown
	}
	if err := a.verifyDebugMaterials(ctx, p, in.Materials); err != nil {
		return DebugPlan{}, err
	}
	if err := a.verifyDebugResources(ctx, p.Tenant, v.Dependencies); err != nil {
		return DebugPlan{}, err
	}
	return DebugPlan{
		Actor: p, RequestDigest: request, Workflow: in.Workflow, Version: in.Version, Purpose: "DEBUG",
		Definition: v.Version.Digest, Manifest: v.Version.ManifestDigest, EngineSubject: permit.EngineSubject,
		PolicyRevision: permit.PolicyRevision, ExpiresAt: permit.ExpiresAt,
	}, nil
}

// verifyDebugResources 仅在已取得真实调试许可后读取目录事实，避免利用目录检查探测未授权对象。
// 每个确切依赖均需当前有效；不得浮动到同资源的最新版本或把目录故障当作空清单。
func (a *VersionDebugAdmission) verifyDebugResources(ctx context.Context, tenant string, deps []DebugDependency) error {
	for _, dep := range deps {
		ok, err := a.resources.CheckWorkflowVersion(ctx, tenant, dep.Resource, dep.Version, dep.Artifact)
		if err != nil || ctx.Err() != nil {
			return PolicyDown
		}
		if !ok {
			return Forbidden
		}
	}
	return nil
}

// verifyDebugMaterials 只接受由已认证原员工可访问的精确材料引用。
// DEBUG 请求没有受信项目绑定，故仅查个人范围；不能在个人与项目权限之间回退。
// 明确不可见返回无权限；错版本、漏回执或权威故障均不得解释为一个有效的拒绝或允许决定。
func (a *VersionDebugAdmission) verifyDebugMaterials(ctx context.Context, p Principal, refs []Ref) error {
	scope := auth.Scope{Tenant: p.Tenant, Environment: p.Environment, Employee: p.Employee,
		Device: p.Device, Lane: p.Lane}
	items := make([]auth.Ref, 0, len(refs))
	for _, r := range refs {
		items = append(items, auth.Ref{ID: r.ID, Version: r.Version, Digest: r.Digest})
	}
	decision, err := a.materials.VerifyMaterials(ctx, scope, "", items)
	switch {
	case err != nil:
		return PolicyDown
	case decision.Outcome == auth.Allow && decision.Reason == auth.Eligible:
		return nil
	case decision.Outcome == auth.Deny && decision.Reason == auth.MaterialUnavailable:
		return Forbidden
	default:
		return PolicyDown
	}
}

// valid 验证投影完整性和资源动作的精确键，再按 Definition 的字符串对象规范化规则重算摘要。
func (v DebugVersionProjection) valid(workflow, version string) bool {
	s := v.Version
	if s.Workflow != workflow || s.ID != version || s.Purpose != "DEBUG" || s.Number < 1 || s.Revision < 1 ||
		s.Created.IsZero() || !digestPattern.MatchString(s.Digest) || !digestPattern.MatchString(s.ManifestDigest) ||
		v.Dependencies == nil || len(v.Dependencies) > 128 {
		return false
	}
	seen := map[[3]string]bool{}
	canonical := make([]map[string]string, 0, len(v.Dependencies))
	for _, d := range v.Dependencies {
		k := [3]string{d.Resource, d.Version, d.Action}
		if seen[k] || !id(d.Resource) || !id(d.Version) || !id(d.Action) || (d.Interface == "" && d.Artifact == "") ||
			(d.Interface != "" && !digestPattern.MatchString(d.Interface)) ||
			(d.Artifact != "" && !digestPattern.MatchString(d.Artifact)) {
			return false
		}
		seen[k] = true
		item := map[string]string{"resource_id": d.Resource, "version": d.Version, "action": d.Action}
		if d.Interface != "" {
			item["interface_digest"] = d.Interface
		}
		if d.Artifact != "" {
			item["artifact_digest"] = d.Artifact
		}
		canonical = append(canonical, item)
	}
	// 保留清单顺序，与 Definition 封存后的实际规范化数组一致；不能重排后接受篡改清单。
	return digest(canonical) == s.ManifestDigest
}
