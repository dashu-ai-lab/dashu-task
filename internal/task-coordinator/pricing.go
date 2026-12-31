package taskcoordinator

import (
	"context"
	"math/big"
	"strings"
	"time"
)

// PricingSource supplies one coherent, current price book and trusted execution
// bounds for the requested profile. Bounds must include all rounds, retries,
// expanded material/context, and tool calls; never copy caps from user input.
// It must return an error if those bounds or current rates cannot be determined.
type PricingSource interface {
	TaskPricing(context.Context, Principal, Input, ConfigFacts) (PricingSnapshot, error)
}

type PricingSnapshot struct {
	Unit, PriceVersion string
	ValidUntil         time.Time
	Resources          []ResourcePricing
}

type ResourcePricing struct {
	Fence Fence
	Model *ModelPricing
	Tools []ToolPricing
	Call  *CallPricing // externally metered non-model, non-MCP resource
	Free  bool         // explicit non-model, non-MCP free classification
}

type ModelPricing struct {
	MaxCalls, MaxInputTokensPerCall, MaxOutputTokensPerCall int64
	InputRate, OutputRate                                   Rate
}

type ToolPricing struct {
	Key     string
	Pricing CallPricing
}

type CallPricing struct {
	MaxCalls int64
	Rate     Rate
}

// Rate expresses Units charged per Quantity of the relevant metric. A zero
// rate must be explicit; an absent rate is never treated as free.
type Rate struct {
	Units    string `json:"units"`
	Quantity int64  `json:"quantity"`
}

type boundedAssessment struct {
	InputAuthority
	source PricingSource
}

func NewBoundedAssessment(inputs InputAuthority, pricing PricingSource) (AssessmentAuthority, error) {
	if inputs == nil || pricing == nil {
		return nil, Invalid
	}
	return &boundedAssessment{inputs, pricing}, nil
}

func (a *boundedAssessment) Estimate(ctx context.Context, p Principal, in Input, config ConfigFacts) (PriceEstimate, error) {
	if !p.valid() {
		return PriceEstimate{}, Unauthorized
	}
	in, err := normalize(in)
	if err != nil {
		return PriceEstimate{}, err
	}
	if !validateFacts(p, resolution(in), config) {
		return PriceEstimate{}, PolicyDown
	}
	snapshot, err := a.source.TaskPricing(ctx, p, in, config)
	if err != nil {
		return PriceEstimate{}, authorityError(err)
	}
	return priceProfile(config, snapshot)
}

func priceProfile(config ConfigFacts, snapshot PricingSnapshot) (PriceEstimate, error) {
	if !id(snapshot.PriceVersion) || !id(snapshot.Unit) || len(snapshot.Unit) > 32 || len(config.Fences) == 0 || len(snapshot.Resources) != len(config.Fences) {
		return PriceEstimate{}, PolicyDown
	}
	plans := make(map[Fence]ResourcePricing, len(snapshot.Resources))
	for _, plan := range snapshot.Resources {
		if _, exists := plans[plan.Fence]; exists {
			return PriceEstimate{}, PolicyDown
		}
		plans[plan.Fence] = plan
	}
	mcp := make(map[Ref][]string)
	for _, selection := range config.Resources {
		if selection.Kind == "MCP" {
			mcp[selection.Resource] = selection.Tools
		}
	}
	out := PriceEstimate{Unit: snapshot.Unit, Quotes: make([]FenceQuote, 0, len(config.Fences))}
	for _, fence := range config.Fences {
		plan, ok := plans[fence]
		if !ok {
			return PriceEstimate{}, PolicyDown
		}
		delete(plans, fence)
		tools, isMCP := mcp[fence.Resource]
		units, ok := priceResource(plan, fence.Resource == config.Model, isMCP, tools)
		if !ok {
			return PriceEstimate{}, PolicyDown
		}
		out.Quotes = append(out.Quotes, FenceQuote{Fence: fence, Units: units})
	}
	return out, nil
}

func priceResource(plan ResourcePricing, isModel, isMCP bool, tools []string) (string, bool) {
	total := new(big.Int)
	switch {
	case isModel:
		m := plan.Model
		if m == nil || plan.Tools != nil || plan.Call != nil || plan.Free {
			return "", false
		}
		per, ok := modelCallUnits(m, m.MaxInputTokensPerCall, m.MaxOutputTokensPerCall)
		if !ok || m.MaxCalls < 1 {
			return "", false
		}
		total.Mul(per, big.NewInt(m.MaxCalls))
	case isMCP:
		if plan.Model != nil || plan.Call != nil || plan.Free || len(tools) == 0 || len(plan.Tools) != len(tools) {
			return "", false
		}
		wanted := make(map[string]bool, len(tools))
		for _, key := range tools {
			wanted[key] = true
		}
		for _, tool := range plan.Tools {
			if !wanted[tool.Key] {
				return "", false
			}
			delete(wanted, tool.Key)
			units, ok := meteredCallUnits(tool.Pricing)
			if !ok {
				return "", false
			}
			total.Add(total, units.Mul(units, big.NewInt(tool.Pricing.MaxCalls)))
		}
	default:
		if plan.Model != nil || plan.Tools != nil || plan.Free == (plan.Call != nil) {
			return "", false
		}
		if plan.Call != nil {
			per, ok := meteredCallUnits(*plan.Call)
			if !ok {
				return "", false
			}
			total.Mul(per, big.NewInt(plan.Call.MaxCalls))
		}
	}
	// The reservation contract takes integer units. Apply the same per-dispatch
	// ceiling at preview time; ceiling the aggregate only would underestimate.
	s := total.String()
	return s, quoteUnits.MatchString(s)
}

func wholeUnits(amount *big.Int) *big.Int {
	q, rem := new(big.Int), new(big.Int)
	q.QuoRem(amount, big.NewInt(100_000_000), rem)
	if rem.Sign() > 0 {
		q.Add(q, big.NewInt(1))
	}
	return q
}

func modelCallUnits(m *ModelPricing, inputTokens, outputTokens int64) (*big.Int, bool) {
	if m == nil || inputTokens < 1 || outputTokens < 1 || inputTokens > m.MaxInputTokensPerCall || outputTokens > m.MaxOutputTokensPerCall {
		return nil, false
	}
	input, okIn := charge(m.InputRate, inputTokens, 1)
	output, okOut := charge(m.OutputRate, outputTokens, 1)
	if !okIn || !okOut {
		return nil, false
	}
	units := wholeUnits(new(big.Int).Add(input, output))
	return units, units.Sign() > 0 && quoteUnits.MatchString(units.String())
}

func meteredCallUnits(p CallPricing) (*big.Int, bool) {
	if p.MaxCalls < 1 {
		return nil, false
	}
	amount, ok := charge(p.Rate, 1, 1)
	if !ok {
		return nil, false
	}
	units := wholeUnits(amount)
	// The current reservation contract disallows zero-unit physical calls.
	return units, units.Sign() > 0 && quoteUnits.MatchString(units.String())
}

// DispatchBudget is derived for one actual prepared model/tool request. The
// gateway must supply its measured input (including expanded context) and the
// output cap it will enforce on the provider; neither is trusted desktop JSON.
type DispatchBudget struct {
	Unit, PriceVersion string
	Units, MaxCalls    int64
	ValidUntil         time.Time
}

func QuoteTaskDispatch(ctx context.Context, source PricingSource, p Principal, in Input, config Config, fence Fence, logicalModel, tool string, inputTokens, maxOutputTokens int64) (DispatchBudget, error) {
	if source == nil || !p.valid() || !config.Ref.valid() || configDigest(p, config) != config.Ref.Digest {
		return DispatchBudget{}, PolicyDown
	}
	in, err := normalize(in)
	if err != nil {
		return DispatchBudget{}, err
	}
	if !validateFacts(p, resolution(in), config.ConfigFacts) {
		return DispatchBudget{}, Conflict
	}
	snapshot, err := source.TaskPricing(ctx, p, in, config.ConfigFacts)
	if err != nil {
		return DispatchBudget{}, authorityError(err)
	}
	if !time.Now().Before(snapshot.ValidUntil) {
		return DispatchBudget{}, Conflict
	}
	if _, err := priceProfile(config.ConfigFacts, snapshot); err != nil {
		return DispatchBudget{}, err
	}
	for _, plan := range snapshot.Resources {
		if plan.Fence != fence {
			continue
		}
		var units *big.Int
		var max int64
		var ok bool
		switch {
		case plan.Model != nil && logicalModel == config.LogicalModel && tool == "":
			units, ok = modelCallUnits(plan.Model, inputTokens, maxOutputTokens)
			max = plan.Model.MaxCalls
		case plan.Tools != nil && logicalModel == "" && tool != "" && inputTokens == 0 && maxOutputTokens == 0:
			for _, t := range plan.Tools {
				if t.Key == tool {
					units, ok = meteredCallUnits(t.Pricing)
					max = t.Pricing.MaxCalls
					break
				}
			}
		}
		if !ok || !units.IsInt64() || max < 1 {
			return DispatchBudget{}, Forbidden
		}
		return DispatchBudget{snapshot.Unit, snapshot.PriceVersion, units.Int64(), max, snapshot.ValidUntil}, nil
	}
	return DispatchBudget{}, Forbidden
}

// PriceHistoricalDispatch prices verified consumption with the exact archived
// tariff. Its effective interval is checked at reservation, not at settlement.
// Actual usage is neither capped at the reserved estimate nor silently clipped.
func PriceHistoricalDispatch(ctx context.Context, source HistoricalTariffSource, scope TariffScope, unit, version string, reservedAt time.Time, fence Fence, logicalModel, tool string, inputTokens, outputTokens, toolCalls int64) (int64, error) {
	if source == nil || !id(unit) || !id(version) || reservedAt.IsZero() || inputTokens < 0 || outputTokens < 0 || toolCalls < 0 {
		return 0, PolicyDown
	}
	book, err := source.TariffAtVersion(ctx, scope, version)
	if err != nil {
		return 0, authorityError(err)
	}
	if book.Version != version || book.Unit != unit || !book.active(scope, reservedAt) || len(book.Resources) > 10000 {
		return 0, PolicyDown
	}
	var tariff *ResourceTariff
	for i := range book.Resources {
		r := &book.Resources[i]
		if r.Fence == fence {
			if tariff != nil || !r.valid() {
				return 0, PolicyDown
			}
			tariff = r
		}
	}
	if tariff == nil {
		return 0, PolicyDown
	}
	amount := new(big.Int)
	switch {
	case tariff.Model != nil && id(logicalModel) && tool == "" && toolCalls == 0 && (inputTokens > 0 || outputTokens > 0):
		if inputTokens > 0 {
			part, _ := charge(tariff.Model.Input, inputTokens, 1)
			amount.Add(amount, part)
		}
		if outputTokens > 0 {
			part, _ := charge(tariff.Model.Output, outputTokens, 1)
			amount.Add(amount, part)
		}
	case tariff.Tools != nil && logicalModel == "" && id(tool) && toolCalls == 1 && inputTokens == 0 && outputTokens == 0:
		rate, ok := tariff.Tools[tool]
		if !ok {
			return 0, PolicyDown
		}
		amount, _ = charge(rate, 1, 1)
	default:
		return 0, Conflict
	}
	units := wholeUnits(amount)
	if !units.IsInt64() || !quoteUnits.MatchString(units.String()) {
		return 0, PolicyDown
	}
	return units.Int64(), nil
}

// Round each per-call charge up before multiplication, so fractional units
// cannot be lost across repeated calls. No binary floating point is used.
func charge(rate Rate, usage, calls int64) (*big.Int, bool) {
	if !quoteUnits.MatchString(rate.Units) || rate.Quantity < 1 || usage < 1 || calls < 1 {
		return nil, false
	}
	decimal := strings.SplitN(rate.Units, ".", 2)
	frac := ""
	if len(decimal) == 2 {
		frac = decimal[1]
	}
	amount, _ := new(big.Int).SetString(decimal[0]+frac+strings.Repeat("0", 8-len(frac)), 10)
	amount.Mul(amount, big.NewInt(usage))
	q, rem := new(big.Int), new(big.Int)
	q.QuoRem(amount, big.NewInt(rate.Quantity), rem)
	if rem.Sign() != 0 {
		q.Add(q, big.NewInt(1))
	}
	return q.Mul(q, big.NewInt(calls)), true
}
