package taskcoordinator

import (
	"context"
	"testing"
	"time"
)

type boundsSourceFunc func(context.Context, Principal, Input, ConfigFacts) (ExecutionBounds, error)

func (f boundsSourceFunc) TaskBounds(ctx context.Context, p Principal, in Input, c ConfigFacts) (ExecutionBounds, error) {
	return f(ctx, p, in, c)
}

func tariffFixture(c ConfigFacts, from time.Time) TariffVersion {
	return TariffVersion{Scope: TariffScope{principal.Tenant, principal.Environment}, Unit: "TOKEN", Version: "rate-v1", EffectiveAt: from, EndsAt: from.Add(time.Hour), Resources: []ResourceTariff{
		{Fence: c.Fences[0], Model: &ModelTariff{Rate{"2", 1000}, Rate{"4", 1000}}},
		{Fence: c.Fences[1], Tools: map[string]Rate{"read": {"0.75", 1}, "other": {"20", 1}}},
	}}
}

func TestStaticTariffSwitchAndIsolation(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	var runtime testAuthority
	config, _ := runtime.Resolve(ctx, principal, resolution(testInput()))
	first := tariffFixture(config, start)
	second := tariffFixture(config, first.EndsAt)
	second.Version = "rate-v2"
	second.Resources[0].Model.Input.Units = "5"
	book, err := NewStaticTariffs([]TariffVersion{second, first})
	if err != nil {
		t.Fatal(err)
	}
	first.Resources[0].Model.Input.Units = "999"
	now := start.Add(-time.Nanosecond)
	book.now = func() time.Time { return now }
	_, err = book.CurrentTariff(ctx, first.Scope)
	expectErr(t, err, PolicyDown)
	now = start
	v, err := book.CurrentTariff(ctx, first.Scope)
	if err != nil || v.Version != "rate-v1" || v.Resources[0].Model.Input.Units != "2" {
		t.Fatal(v, err)
	}
	v.Resources[1].Tools["read"] = Rate{"999", 1}
	v, err = book.CurrentTariff(ctx, first.Scope)
	if err != nil || v.Resources[1].Tools["read"].Units != "0.75" {
		t.Fatal("tariff return was mutable", v, err)
	}
	_, err = book.CurrentTariff(ctx, TariffScope{"other-tenant", principal.Environment})
	expectErr(t, err, PolicyDown)
	_, err = book.CurrentTariff(ctx, TariffScope{principal.Tenant, "other-environment"})
	expectErr(t, err, PolicyDown)
	now = second.EffectiveAt
	v, err = book.CurrentTariff(ctx, first.Scope)
	if err != nil || v.Version != "rate-v2" || v.Resources[0].Model.Input.Units != "5" {
		t.Fatal(v, err)
	}
	now = second.EndsAt
	_, err = book.CurrentTariff(ctx, first.Scope)
	expectErr(t, err, PolicyDown)
	second.EffectiveAt = first.EndsAt.Add(-time.Nanosecond)
	_, err = NewStaticTariffs([]TariffVersion{first, second})
	expectErr(t, err, Invalid)
}

func TestSettlementUsesArchivedTariffNotCurrent(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	var runtime testAuthority
	config, _ := runtime.Resolve(ctx, principal, resolution(testInput()))
	original := tariffFixture(config, start)
	current := tariffFixture(config, original.EndsAt)
	current.Version = "rate-v2"
	current.Resources[0].Model.Input.Units = "20"
	book, err := NewStaticTariffs([]TariffVersion{original, current})
	if err != nil {
		t.Fatal(err)
	}
	book.now = func() time.Time { return current.EffectiveAt }
	at := original.EffectiveAt.Add(time.Minute)
	amount, err := PriceHistoricalDispatch(ctx, book, original.Scope, original.Unit, original.Version, at, config.Fences[0], config.LogicalModel, "", 600, 0, 0)
	if err != nil || amount != 2 {
		t.Fatal(amount, err)
	}
	amount, err = PriceHistoricalDispatch(ctx, book, original.Scope, original.Unit, original.Version, at, config.Fences[1], "", "read", 0, 0, 1)
	if err != nil || amount != 1 {
		t.Fatal(amount, err)
	}
	_, err = PriceHistoricalDispatch(ctx, book, original.Scope, original.Unit, current.Version, at, config.Fences[0], config.LogicalModel, "", 600, 0, 0)
	expectErr(t, err, PolicyDown)
	_, err = PriceHistoricalDispatch(ctx, book, original.Scope, original.Unit, "missing", at, config.Fences[0], config.LogicalModel, "", 600, 0, 0)
	expectErr(t, err, PolicyDown)
}

func TestBoundedPricingJoinsOnlyCurrentExactFacts(t *testing.T) {
	ctx := context.Background()
	in := testInput()
	var runtime testAuthority
	c, _ := runtime.Resolve(ctx, principal, resolution(in))
	start := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	book, err := NewStaticTariffs([]TariffVersion{tariffFixture(c, start)})
	if err != nil {
		t.Fatal(err)
	}
	now := start
	book.now = func() time.Time { return now }
	validUntil := start.Add(time.Minute)
	bounds := []ResourceBounds{
		{Fence: c.Fences[0], MaxCalls: 3, MaxInputTokensPerCall: 1000, MaxOutputTokensPerCall: 500},
		{Fence: c.Fences[1], ToolCalls: map[string]int64{"read": 2}},
	}
	source := &boundedPricingSource{tariffs: book, now: book.now, bounds: boundsSourceFunc(func(_ context.Context, p Principal, input Input, config ConfigFacts) (ExecutionBounds, error) {
		if p != principal || digest(input) != digest(in) || digest(c) != digest(config) {
			t.Fatal("upstream task scope or profile changed")
		}
		return ExecutionBounds{validUntil, bounds}, nil
	})}
	policy, err := NewBoundedAssessment(&assessmentFixture{}, source)
	if err != nil {
		t.Fatal(err)
	}
	out, err := policy.Estimate(ctx, principal, in, c)
	if err != nil || len(out.Quotes) != 2 || out.Quotes[0].Units != "12" || out.Quotes[1].Units != "2" {
		t.Fatal(out, err)
	}
	bounds[1].ToolCalls = map[string]int64{"other": 2}
	_, err = policy.Estimate(ctx, principal, in, c)
	expectErr(t, err, PolicyDown)
	bounds[1].ToolCalls = map[string]int64{"read": 2}
	bounds[1].Fence.Generation++
	_, err = policy.Estimate(ctx, principal, in, c)
	expectErr(t, err, PolicyDown)
	bounds[1].Fence = c.Fences[1]
	now = validUntil
	_, err = policy.Estimate(ctx, principal, in, c)
	expectErr(t, err, PolicyDown)
}
