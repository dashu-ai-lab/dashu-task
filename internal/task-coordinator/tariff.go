package taskcoordinator

import (
	"context"

	"maps"
	"sort"
	"time"
)

// ExecutionBoundsSource reads authoritative caps for the exact input and
// profile. It must fail if the runtime cannot enforce those caps. Free
// resources still appear in the snapshot; no missing entry implies zero cost.
type ExecutionBoundsSource interface {
	TaskBounds(context.Context, Principal, Input, ConfigFacts) (ExecutionBounds, error)
}

type ExecutionBounds struct {
	ValidUntil time.Time
	Resources  []ResourceBounds
}

type ResourceBounds struct {
	Fence                  Fence            `json:"fence"`
	MaxCalls               int64            `json:"max_calls,omitempty"`
	MaxInputTokensPerCall  int64            `json:"max_input_tokens_per_call,omitempty"`
	MaxOutputTokensPerCall int64            `json:"max_output_tokens_per_call,omitempty"`
	ToolCalls              map[string]int64 `json:"tool_calls,omitempty"`
}

type TariffScope struct{ Tenant, Environment string }

type ModelTariff struct {
	Input  Rate `json:"input"`
	Output Rate `json:"output"`
}

type ResourceTariff struct {
	Fence Fence           `json:"fence"`
	Model *ModelTariff    `json:"model,omitempty"`
	Tools map[string]Rate `json:"tools,omitempty"`
	Call  *Rate           `json:"call,omitempty"`
	Free  bool            `json:"free,omitempty"`
}

type TariffVersion struct {
	Scope               TariffScope
	Unit, Version       string
	EffectiveAt, EndsAt time.Time
	Resources           []ResourceTariff
}

// TariffSource must return the currently effective tariff from the rate owner.
// It does not need task instructions, employee identity or material contents.
type TariffSource interface {
	CurrentTariff(context.Context, TariffScope) (TariffVersion, error)
}

type boundedPricingSource struct {
	tariffs TariffSource
	bounds  ExecutionBoundsSource
	now     func() time.Time
}

func NewBoundedPricingSource(tariffs TariffSource, bounds ExecutionBoundsSource) (PricingSource, error) {
	if tariffs == nil || bounds == nil {
		return nil, Invalid
	}
	return &boundedPricingSource{tariffs, bounds, time.Now}, nil
}

func (s *boundedPricingSource) TaskPricing(ctx context.Context, p Principal, in Input, c ConfigFacts) (PricingSnapshot, error) {
	if !p.valid() || !validateFacts(p, resolution(in), c) {
		return PricingSnapshot{}, PolicyDown
	}
	caps, err := s.bounds.TaskBounds(ctx, p, in, c)
	if err != nil {
		return PricingSnapshot{}, authorityError(err)
	}
	if !s.now().Before(caps.ValidUntil) || len(caps.Resources) != len(c.Fences) {
		return PricingSnapshot{}, PolicyDown
	}
	scope := TariffScope{p.Tenant, p.Environment}
	book, err := s.tariffs.CurrentTariff(ctx, scope)
	if err != nil {
		return PricingSnapshot{}, authorityError(err)
	}
	now := s.now()
	if !now.Before(caps.ValidUntil) || !book.active(scope, now) {
		return PricingSnapshot{}, PolicyDown
	}
	if ctx.Err() != nil {
		return PricingSnapshot{}, PolicyDown
	}
	return joinPricing(c, caps, book)
}

func (b TariffVersion) active(scope TariffScope, now time.Time) bool {
	return b.Scope == scope && !b.EffectiveAt.IsZero() && !now.Before(b.EffectiveAt) && now.Before(b.EndsAt)
}

func joinPricing(c ConfigFacts, caps ExecutionBounds, book TariffVersion) (PricingSnapshot, error) {
	if !id(book.Version) || !id(book.Unit) || len(book.Unit) > 32 || len(book.Resources) > 10000 {
		return PricingSnapshot{}, PolicyDown
	}
	rates := make(map[Fence]ResourceTariff, len(book.Resources))
	for _, r := range book.Resources {
		if _, exists := rates[r.Fence]; exists {
			return PricingSnapshot{}, PolicyDown
		}
		rates[r.Fence] = r
	}
	limits := make(map[Fence]ResourceBounds, len(caps.Resources))
	for _, limit := range caps.Resources {
		if _, exists := limits[limit.Fence]; exists {
			return PricingSnapshot{}, PolicyDown
		}
		limits[limit.Fence] = limit
	}
	selected := make(map[Ref][]string)
	for _, r := range c.Resources {
		if r.Kind == "MCP" {
			selected[r.Resource] = r.Tools
		}
	}
	out := PricingSnapshot{Unit: book.Unit, PriceVersion: book.Version, ValidUntil: caps.ValidUntil, Resources: make([]ResourcePricing, 0, len(c.Fences))}
	if book.EndsAt.Before(out.ValidUntil) {
		out.ValidUntil = book.EndsAt
	}
	for _, fence := range c.Fences {
		limit, haveLimit := limits[fence]
		rate, haveRate := rates[fence]
		if !haveLimit || !haveRate || !rate.valid() {
			return PricingSnapshot{}, PolicyDown
		}
		tools, mcp := selected[fence.Resource]
		plan := ResourcePricing{Fence: fence}
		switch {
		case fence.Resource == c.Model:
			if rate.Model == nil || limit.ToolCalls != nil || limit.MaxCalls < 1 || limit.MaxInputTokensPerCall < 1 || limit.MaxOutputTokensPerCall < 1 {
				return PricingSnapshot{}, PolicyDown
			}
			plan.Model = &ModelPricing{limit.MaxCalls, limit.MaxInputTokensPerCall, limit.MaxOutputTokensPerCall, rate.Model.Input, rate.Model.Output}
		case mcp:
			if rate.Tools == nil || limit.MaxCalls != 0 || limit.MaxInputTokensPerCall != 0 || limit.MaxOutputTokensPerCall != 0 || len(limit.ToolCalls) != len(tools) {
				return PricingSnapshot{}, PolicyDown
			}
			plan.Tools = make([]ToolPricing, 0, len(tools))
			for _, key := range tools {
				price, ok := rate.Tools[key]
				calls := limit.ToolCalls[key]
				if !ok || calls < 1 {
					return PricingSnapshot{}, PolicyDown
				}
				plan.Tools = append(plan.Tools, ToolPricing{key, CallPricing{calls, price}})
			}
		default:
			if limit.ToolCalls != nil || limit.MaxInputTokensPerCall != 0 || limit.MaxOutputTokensPerCall != 0 {
				return PricingSnapshot{}, PolicyDown
			}
			if rate.Call != nil && limit.MaxCalls > 0 {
				plan.Call = &CallPricing{limit.MaxCalls, *rate.Call}
			} else if rate.Free && limit.MaxCalls == 0 {
				plan.Free = true
			} else {
				return PricingSnapshot{}, PolicyDown
			}
		}
		out.Resources = append(out.Resources, plan)
	}
	return out, nil
}

func validTariffVersion(b TariffVersion) bool {
	if !id(b.Scope.Tenant) || !id(b.Scope.Environment) || !id(b.Version) || !id(b.Unit) || len(b.Unit) > 32 ||
		b.EffectiveAt.IsZero() || !b.EndsAt.After(b.EffectiveAt) || len(b.Resources) == 0 || len(b.Resources) > 10000 {
		return false
	}
	seen := make(map[Fence]bool, len(b.Resources))
	for _, r := range b.Resources {
		if seen[r.Fence] || !r.valid() {
			return false
		}
		seen[r.Fence] = true
	}
	return true
}

// StaticTariffs reads an explicitly supplied immutable snapshot; it is suitable
// for an operator-provided tariff configuration, not a mirror of a live rate
// owner. An expired snapshot never serves as a fallback.
type StaticTariffs struct {
	versions map[TariffScope][]TariffVersion
	now      func() time.Time
}

func NewStaticTariffs(books []TariffVersion) (*StaticTariffs, error) {
	if len(books) == 0 || len(books) > 1000 {
		return nil, Invalid
	}
	s := &StaticTariffs{versions: make(map[TariffScope][]TariffVersion), now: time.Now}
	for _, b := range books {
		if !validTariffVersion(b) {
			return nil, Invalid
		}
		s.versions[b.Scope] = append(s.versions[b.Scope], cloneTariff(b))
	}
	for _, v := range s.versions {
		sort.Slice(v, func(i, j int) bool { return v[i].EffectiveAt.Before(v[j].EffectiveAt) })
		seen := map[string]bool{}
		for i, b := range v {
			if seen[b.Version] || (i > 0 && b.EffectiveAt.Before(v[i-1].EndsAt)) {
				return nil, Invalid
			}
			seen[b.Version] = true
		}
	}
	return s, nil
}

func (s *StaticTariffs) CurrentTariff(ctx context.Context, scope TariffScope) (TariffVersion, error) {
	if ctx.Err() != nil {
		return TariffVersion{}, PolicyDown
	}
	v, now := s.versions[scope], s.now()
	i := sort.Search(len(v), func(i int) bool { return v[i].EffectiveAt.After(now) }) - 1
	if i < 0 || !v[i].active(scope, now) {
		return TariffVersion{}, PolicyDown
	}
	return cloneTariff(v[i]), nil
}

// HistoricalTariffSource reads an immutable version, including expired ones.
// Settlement must never fall back to CurrentTariff on a missing version.
type HistoricalTariffSource interface {
	TariffAtVersion(context.Context, TariffScope, string) (TariffVersion, error)
}

func (s *StaticTariffs) TariffAtVersion(ctx context.Context, scope TariffScope, version string) (TariffVersion, error) {
	if ctx.Err() != nil || !id(version) {
		return TariffVersion{}, PolicyDown
	}
	for _, b := range s.versions[scope] {
		if b.Version == version {
			return cloneTariff(b), nil
		}
	}
	return TariffVersion{}, PolicyDown
}

func cloneTariff(b TariffVersion) TariffVersion {
	b.Resources = append([]ResourceTariff(nil), b.Resources...)
	for i := range b.Resources {
		r := &b.Resources[i]
		if r.Model != nil {
			m := *r.Model
			r.Model = &m
		}
		if r.Call != nil {
			c := *r.Call
			r.Call = &c
		}
		r.Tools = maps.Clone(r.Tools)
	}
	return b
}

func (r ResourceTariff) valid() bool {
	if !r.Fence.Resource.valid() || !id(r.Fence.Binding) || r.Fence.Generation < 1 || r.Fence.Generation > 9007199254740991 {
		return false
	}
	validRate := func(rate Rate) bool { return rate.Quantity > 0 && quoteUnits.MatchString(rate.Units) }
	switch {
	case r.Model != nil:
		return r.Call == nil && r.Tools == nil && !r.Free && validRate(r.Model.Input) && validRate(r.Model.Output)
	case r.Call != nil:
		return r.Tools == nil && !r.Free && validRate(*r.Call)
	case r.Tools != nil:
		if r.Free || len(r.Tools) == 0 || len(r.Tools) > 1000 {
			return false
		}
		for key, rate := range r.Tools {
			if !id(key) || !validRate(rate) {
				return false
			}
		}
		return true
	default:
		return r.Free
	}
}
