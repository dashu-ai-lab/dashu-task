// Package taskcoordinator owns formal task acceptance, not execution or identity.
package taskcoordinator

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Fault 是层间具名带码错误，携带已登记六位码与可安全展示的错误描述。
type Fault int

// 已登记六位码与可安全展示描述的唯一映射；不把原因链或敏感原文写入描述。
var faultDescriptions = map[Fault]string{
	400001: "请求结构不合法", 400002: "缺必填参数或请求头", Invalid: "参数值不合法",
	Unauthorized: "未认证", CredentialExpired: "凭据已过期", Forbidden: "无权访问",
	NotFound: "对象不存在或不可见", Conflict: "状态冲突", KeyConflict: "幂等键参数冲突",
	Internal: "内部错误", PolicyDown: "权威依赖不可用", Unknown: "结果未知",
}

// Describe 返回该错误码对应的可安全展示描述；未登记码收敛为内部错误描述。
func (f Fault) Describe() string {
	message, ok := faultDescriptions[f]
	if !ok {
		return faultDescriptions[Internal]
	}
	return message
}

// Code 返回已登记六位码；未登记码收敛为内部错误码，不向上游猜测编号。
func (f Fault) Code() Fault {
	if _, ok := faultDescriptions[f]; !ok {
		return Internal
	}
	return f
}

// Error 同时带错误码与错误描述，原因链不得进入响应正文或日志。
func (f Fault) Error() string { return fmt.Sprintf("task fault %d: %s", f.Code(), f.Code().Describe()) }

// Wrap 保留层间原因链，但不把原因文本并入可安全展示描述。
func (f Fault) Wrap(cause error) error {
	if cause == nil {
		return f
	}
	return &FaultCause{code: f.Code(), cause: cause}
}

// FaultCause 是带码错误与原因链的层间载体，错误文本只暴露码与描述。
type FaultCause struct {
	code  Fault
	cause error
}

// Error 只返回码与可安全展示描述，原因链不进响应正文或日志。
func (e *FaultCause) Error() string { return e.code.Error() }

// Unwrap 供上层诊断定位原因，不参与对外取码与描述映射。
func (e *FaultCause) Unwrap() error { return e.cause }

// As 让 errors.As 仍可按已登记码取回原 Fault，不因包装丢码。
func (e *FaultCause) As(target any) bool {
	code, ok := target.(*Fault)
	if !ok {
		return false
	}
	*code = e.code
	return true
}

const (
	Invalid           Fault = 400003
	Unauthorized      Fault = 401001
	CredentialExpired Fault = 401002
	Forbidden         Fault = 403001
	NotFound          Fault = 404001
	Conflict          Fault = 409001
	KeyConflict       Fault = 409002
	Internal          Fault = 500001
	PolicyDown        Fault = 503002
	Unknown           Fault = 504001
)

type Principal struct{ Tenant, Environment, Employee, Device, Lane string }
type Ref struct {
	ID      string `json:"id"`
	Version string `json:"version_id"`
	Digest  string `json:"digest"`
}
type Selection struct {
	Kind     string   `json:"kind"`
	Resource Ref      `json:"resource_ref"`
	Tools    []string `json:"tool_keys"`
}
type Input struct {
	Kind        string      `json:"kind"`
	Project     string      `json:"project_ref,omitempty"`
	Instruction string      `json:"instruction"`
	Materials   []Ref       `json:"material_refs"`
	Mode        string      `json:"execution_mode"`
	Base        Ref         `json:"runtime_config_ref"`
	Resources   []Selection `json:"runtime_resources"`
}
type ResolutionInput struct {
	Base      Ref         `json:"runtime_config_ref"`
	Resources []Selection `json:"runtime_resources"`
	Engine    string      `json:"engine"`
	Mode      string      `json:"execution_mode"`
	Project   *string     `json:"project_ref"`
}
type Fence struct {
	Resource   Ref    `json:"resource_ref"`
	Binding    string `json:"binding_id"`
	Generation int64  `json:"generation"`
}

// ConfigFacts must be derived from authoritative catalog, binding and access sources.
// No credentials, provider endpoint or caller-supplied authorization facts are stored.
type ConfigFacts struct {
	Base              Ref          `json:"base_runtime_config_ref"`
	Model             Ref          `json:"model_resource_ref"`
	LogicalModel      string       `json:"logical_model_id"`
	Resources         []Selection  `json:"runtime_resources"`
	Dependencies      []Ref        `json:"dependency_refs"`
	Fences            []Fence      `json:"binding_fences"`
	Engine            string       `json:"engine"`
	Mode              string       `json:"execution_mode"`
	Project           *string      `json:"project_ref"`
	Environment       string       `json:"environment_ref"`
	Lane              string       `json:"lane_key"`
	BindingGeneration string       `json:"binding_generation_ref"`
	HarnessPlan       *HarnessPlan `json:"harness_plan,omitempty"`
}

// ArtifactFences are separate from metered model/tool bindings.
type HarnessPlan struct {
	SchemaVersion      int            `json:"schema_version"`
	RuntimeProfile     Ref            `json:"runtime_profile_ref"`
	PlatformPrompt     Ref            `json:"platform_prompt_ref"`
	EnterpriseTemplate *Ref           `json:"enterprise_template_ref"`
	TemplateVars       map[string]any `json:"template_vars"`
	BuiltinTools       []string       `json:"builtin_tool_keys"`
	ArtifactFences     []Fence        `json:"artifact_fences"`
}

func (h *HarnessPlan) valid() bool {
	if h.SchemaVersion != 1 || !h.RuntimeProfile.valid() || !h.PlatformPrompt.valid() ||
		h.TemplateVars == nil || len(h.TemplateVars) > 16 || h.BuiltinTools == nil || len(h.BuiltinTools) != 0 {
		return false
	}
	refs := []Ref{h.RuntimeProfile, h.PlatformPrompt}
	if h.EnterpriseTemplate != nil {
		refs = append(refs, *h.EnterpriseTemplate)
	} else if len(h.TemplateVars) != 0 {
		return false
	}
	if len(h.ArtifactFences) != len(refs) {
		return false
	}
	seen := map[string]bool{}
	for i, r := range refs {
		f := h.ArtifactFences[i]
		if !r.valid() || seen[r.ID] || f.Resource != r || !id(f.Binding) || f.Generation < 1 || f.Generation > 9007199254740991 {
			return false
		}
		seen[r.ID] = true
	}
	for key, value := range h.TemplateVars {
		if !id(key) || !validPlanVar(value) {
			return false
		}
	}
	return true
}

func validPlanVar(value any) bool {
	switch v := value.(type) {
	case string:
		return id(v)
	case bool:
		return true
	case int:
		return v >= -1000000000 && v <= 1000000000
	case int64:
		return v >= -1000000000 && v <= 1000000000
	case float64:
		return v >= -1000000000 && v <= 1000000000 && float64(int64(v)) == v && (v != 0 || 1/v > 0)
	default:
		return false
	}
}

type Config struct {
	Ref Ref `json:"effective_runtime_config_ref"`
	ConfigFacts
	Expires time.Time `json:"preview_expires_at"`
}
type Resolution struct {
	Ref     Ref       `json:"effective_runtime_config_ref"`
	Expires time.Time `json:"preview_expires_at"`
}
type Budget struct {
	Status string `json:"status"`
	Units  string `json:"estimated_units"`
	Unit   string `json:"unit"`
}
type Issue struct {
	Kind    string   `json:"kind"`
	Message string   `json:"message"`
	Choices []string `json:"choices"`
}
type Assessment struct {
	Budget  Budget   `json:"budget"`
	Modes   []string `json:"allowed_execution_modes"`
	Missing []string `json:"missing_permissions"`
	Issues  []Issue  `json:"blocking_issues"`
	Outputs []string `json:"expected_outputs"`
}
type Preview struct {
	Input       Input  `json:"input"`
	InputDigest string `json:"input_digest"`
	Assessment
	Expires      time.Time     `json:"expires_at"`
	Digest       string        `json:"preview_digest"`
	Continuation *Continuation `json:"continuation"`
	Effective    *Ref          `json:"effective_runtime_config_ref"`
}
type Continuation struct {
	Parent    string `json:"parent_task_id"`
	Artifacts []Ref  `json:"artifact_refs"`
}
type Submit struct {
	Input         Input  `json:"input"`
	PreviewDigest string `json:"preview_digest"`
}
type Accepted struct {
	Operation string `json:"operation_id"`
	Status    string `json:"status"`
	Task      string `json:"task_id"`
}
type Operation struct {
	ID      string    `json:"id"`
	Task    string    `json:"task_id"`
	Status  string    `json:"status"`
	Failure *int64    `json:"failure_code"`
	Updated time.Time `json:"updated_at"`
}
type Task struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Project   *string   `json:"project_ref"`
	Status    string    `json:"status"`
	Stage     string    `json:"stage"`
	Attempt   string    `json:"attempt_id"`
	Mode      string    `json:"execution_mode"`
	Operation string    `json:"operation_id"`
	Materials []Ref     `json:"material_refs"`
	Artifacts []Ref     `json:"artifact_refs"`
	Sequence  int64     `json:"snapshot_sequence"`
	Updated   time.Time `json:"updated_at"`
	Actions   []string  `json:"allowed_actions"`
	Profile   string    `json:"runtime_profile"`
	Config    Ref       `json:"runtime_config_ref"`
}

// Authority is a required live dependency. Resolve must check exact catalog
// versions, active bindings, dependency closure, compatibility and permissions.
// Confirm must re-read these facts, never substitute a newer profile.
// Assess verifies actual materials, budget and execution location without holds.
// Authorize checks current action and object visibility, not a cached entitlement.
// Implementations must return a typed Fault or fail closed as PolicyDown.
type Authority interface {
	Authorize(context.Context, Principal, string, string) error
	Resolve(context.Context, Principal, ResolutionInput) (ConfigFacts, error)
	Confirm(context.Context, Principal, Config) error
	Assess(context.Context, Principal, Input, ResolveForAssessment) (Assessment, error)
}

var idPattern = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)
var keyPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)
var digestPattern = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
var unitsPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)(\.[0-9]+)?$`)

func id(s string) bool    { return idPattern.MatchString(s) }
func (r Ref) valid() bool { return id(r.ID) && id(r.Version) && digestPattern.MatchString(r.Digest) }
func (p Principal) valid() bool {
	return id(p.Tenant) && id(p.Environment) && id(p.Employee) && id(p.Device) && id(p.Lane)
}
func digest(v any) string {
	b, e := json.Marshal(v)
	if e != nil {
		panic(e)
	}
	h := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(h[:])
}
func newID() (string, error) {
	var b [16]byte
	if _, e := rand.Read(b[:]); e != nil {
		return "", e
	}
	return hex.EncodeToString(b[:]), nil
}
func project(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
func validMode(s string) bool { return s == "LOCAL" || s == "BACKGROUND" }
func normalizeSelections(in []Selection) ([]Selection, error) {
	if in == nil || len(in) > 100 {
		return nil, Invalid
	}
	out := append([]Selection{}, in...)
	seen := map[string]bool{}
	for i := range out {
		s := &out[i]
		if !s.Resource.valid() || seen[s.Resource.ID] || s.Tools == nil || len(s.Tools) > 100 {
			return nil, Invalid
		}
		seen[s.Resource.ID] = true
		if s.Kind == "MCP" {
			if len(s.Tools) == 0 {
				return nil, Invalid
			}
		} else if (s.Kind != "SKILL" && s.Kind != "PLUGIN") || len(s.Tools) != 0 {
			return nil, Invalid
		}
		s.Tools = append([]string{}, s.Tools...)
		sort.Strings(s.Tools)
		for j, k := range s.Tools {
			if !id(k) || (j > 0 && s.Tools[j-1] == k) {
				return nil, Invalid
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Resource.ID < out[j].Resource.ID })
	return out, nil
}
func normalize(in Input) (Input, error) {
	if (in.Kind != "OPEN_TASK" && in.Kind != "REQUIREMENT") || (in.Kind == "REQUIREMENT" && in.Project == "") || (in.Project != "" && !id(in.Project)) || !validMode(in.Mode) || !in.Base.valid() || !utf8.ValidString(in.Instruction) || strings.TrimSpace(in.Instruction) == "" || utf8.RuneCountInString(in.Instruction) > 4096 || in.Materials == nil || len(in.Materials) > 100 {
		return Input{}, Invalid
	}
	for _, r := range in.Materials {
		if !r.valid() {
			return Input{}, Invalid
		}
	}
	var e error
	in.Resources, e = normalizeSelections(in.Resources)
	return in, e
}
func resolution(in Input) ResolutionInput {
	return ResolutionInput{in.Base, in.Resources, "HARNESS", in.Mode, project(in.Project)}
}
func validateFacts(p Principal, r ResolutionInput, f ConfigFacts) bool {
	if f.Base != r.Base || !f.Model.valid() || !id(f.LogicalModel) || f.Engine != r.Engine || f.Mode != r.Mode || digest(f.Project) != digest(r.Project) || f.Environment != p.Environment || f.Lane != p.Lane || !id(f.BindingGeneration) || f.Dependencies == nil || len(f.Dependencies) > 100 || len(f.Fences) > 201 {
		return false
	}
	selections, e := normalizeSelections(f.Resources)
	if e != nil || digest(selections) != digest(r.Resources) {
		return false
	}
	needed := map[string]Ref{f.Model.ID: f.Model}
	add := func(r Ref) bool {
		if !r.valid() {
			return false
		}
		if old, ok := needed[r.ID]; ok && old != r {
			return false
		}
		needed[r.ID] = r
		return true
	}
	for _, s := range f.Resources {
		if !add(s.Resource) {
			return false
		}
	}
	for _, x := range f.Dependencies {
		if !add(x) {
			return false
		}
	}
	if h := f.HarnessPlan; h != nil {
		if r.Engine != "HARNESS" || r.Mode != "BACKGROUND" || !h.valid() {
			return false
		}
		for _, x := range h.ArtifactFences {
			if _, exists := needed[x.Resource.ID]; exists {
				return false
			}
		}
		for _, x := range f.Resources {
			if x.Kind == "PLUGIN" {
				return false
			}
		}
	}
	for _, x := range f.Fences {
		if y, ok := needed[x.Resource.ID]; !ok || y != x.Resource || !id(x.Binding) || x.Generation < 1 || x.Generation > 9007199254740991 {
			return false
		}
		delete(needed, x.Resource.ID)
	}
	return len(needed) == 0
}

// validModes 验证权威返回的执行模式集合。空数组表示无可用模式，空值不是有效集合。
func validModes(modes []string) bool {
	if modes == nil || len(modes) > 2 || (len(modes) == 2 && modes[0] == modes[1]) {
		return false
	}
	for _, mode := range modes {
		if !validMode(mode) {
			return false
		}
	}
	return true
}

// validAssessment 拒绝异常的权威评估，防止把未知状态作为可确认的预览返回。
func validAssessment(a Assessment) bool {
	status := a.Budget.Status
	if status != "AVAILABLE" && status != "INSUFFICIENT" && status != "UNKNOWN" {
		return false
	}
	if !unitsPattern.MatchString(a.Budget.Units) || !validText(a.Budget.Unit, 256) || !validModes(a.Modes) {
		return false
	}
	if a.Missing == nil || a.Issues == nil || a.Outputs == nil ||
		len(a.Missing) > 100 || len(a.Issues) > 100 || len(a.Outputs) > 100 {
		return false
	}
	for _, m := range a.Missing {
		if !id(m) {
			return false
		}
	}
	for _, o := range a.Outputs {
		if !validText(o, 256) {
			return false
		}
	}
	for _, i := range a.Issues {
		if (i.Kind != "MISSING_MATERIAL" && i.Kind != "AMBIGUOUS_INTENT" && i.Kind != "UNSUPPORTED_OUTPUT") || !validText(i.Message, 4096) || i.Choices == nil || len(i.Choices) > 100 {
			return false
		}
		for _, c := range i.Choices {
			if !validText(c, 256) {
				return false
			}
		}
	}
	return true
}
func validText(s string, n int) bool {
	return utf8.ValidString(s) && len(s) > 0 && utf8.RuneCountInString(s) <= n
}
func allowed(a Assessment, mode string) bool {
	if a.Budget.Status != "AVAILABLE" || len(a.Missing) > 0 || len(a.Issues) > 0 {
		return false
	}
	for _, m := range a.Modes {
		if m == mode {
			return true
		}
	}
	return false
}
