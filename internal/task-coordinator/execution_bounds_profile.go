package taskcoordinator

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"sort"
)

// ExecutionBoundsProfileKey 保持原发布方的规范化摘要，不包含员工、设备或任务正文。
// 字段顺序和既有域前缀属于发布协议，不应因拆仓而变化。
func ExecutionBoundsProfileKey(tenant string, r ResolutionInput, facts ConfigFacts) (string, error) {
	if !id(tenant) || !id(facts.Environment) || !id(facts.Lane) || !r.Base.valid() || r.Engine != "HARNESS" ||
		!validMode(r.Mode) || (r.Project != nil && !id(*r.Project)) {
		return "", PolicyDown
	}
	selections, err := normalizeSelections(r.Resources)
	r.Resources = selections
	scope := Principal{Tenant: tenant, Environment: facts.Environment, Lane: facts.Lane}
	if err != nil || !validateFacts(scope, r, facts) {
		return "", PolicyDown
	}
	facts.Resources = selections
	facts.Dependencies = slices.Clone(facts.Dependencies)
	facts.Fences = slices.Clone(facts.Fences)
	sort.Slice(facts.Dependencies, func(i, j int) bool { return facts.Dependencies[i].ID < facts.Dependencies[j].ID })
	sort.Slice(facts.Fences, func(i, j int) bool { return facts.Fences[i].Resource.ID < facts.Fences[j].Resource.ID })
	if facts.HarnessPlan != nil {
		plan := *facts.HarnessPlan
		plan.ArtifactFences = slices.Clone(plan.ArtifactFences)
		sort.Slice(plan.ArtifactFences, func(i, j int) bool {
			return plan.ArtifactFences[i].Resource.ID < plan.ArtifactFences[j].Resource.ID
		})
		facts.HarnessPlan = &plan
	}
	encoded, err := json.Marshal(struct {
		Domain string      `json:"domain"`
		Tenant string      `json:"tenant"`
		Facts  ConfigFacts `json:"facts"`
	}{"execution-bounds-profile-v1", tenant, facts})
	if err != nil {
		return "", PolicyDown
	}
	key := sha256.Sum256(encoded)
	return "sha256:" + hex.EncodeToString(key[:]), nil
}

// exactBounds 核对能力与发布绑定、模型及 MCP 工具一一对应。
func exactBounds(f ConfigFacts, caps []ResourceBounds) bool {
	if len(caps) != len(f.Fences) {
		return false
	}
	byFence := make(map[Fence]ResourceBounds, len(caps))
	for _, c := range caps {
		if _, seen := byFence[c.Fence]; seen || c.MaxCalls < 0 ||
			c.MaxInputTokensPerCall < 0 || c.MaxOutputTokensPerCall < 0 {
			return false
		}
		byFence[c.Fence] = c
	}
	tools := make(map[Ref][]string)
	for _, r := range f.Resources {
		if r.Kind == "MCP" {
			tools[r.Resource] = r.Tools
		}
	}
	for _, fence := range f.Fences {
		c, found := byFence[fence]
		if !found {
			return false
		}
		switch selected, mcp := tools[fence.Resource]; {
		case fence.Resource == f.Model:
			if c.ToolCalls != nil || c.MaxCalls == 0 || c.MaxInputTokensPerCall == 0 || c.MaxOutputTokensPerCall == 0 {
				return false
			}
		case mcp:
			if c.ToolCalls == nil || c.MaxCalls != 0 || c.MaxInputTokensPerCall != 0 ||
				c.MaxOutputTokensPerCall != 0 || len(c.ToolCalls) != len(selected) {
				return false
			}
			for _, key := range selected {
				if c.ToolCalls[key] <= 0 {
					return false
				}
			}
		default:
			if c.ToolCalls != nil || c.MaxInputTokensPerCall != 0 || c.MaxOutputTokensPerCall != 0 {
				return false
			}
		}
	}
	return true
}
