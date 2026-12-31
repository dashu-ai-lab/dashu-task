package taskcoordinator

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"
)

type pricingSourceFunc func(context.Context, Principal, Input, ConfigFacts) (PricingSnapshot, error)

func (f pricingSourceFunc) TaskPricing(ctx context.Context, p Principal, in Input, c ConfigFacts) (PricingSnapshot, error) {
	return f(ctx, p, in, c)
}

func pricingFixture(c ConfigFacts) PricingSnapshot {
	return PricingSnapshot{Unit: "TOKEN", PriceVersion: "rate-v1", Resources: []ResourcePricing{
		{Fence: c.Fences[0], Model: &ModelPricing{MaxCalls: 3, MaxInputTokensPerCall: 1000, MaxOutputTokensPerCall: 500, InputRate: Rate{"2", 1000}, OutputRate: Rate{"4", 1000}}},
		{Fence: c.Fences[1], Tools: []ToolPricing{{"read", CallPricing{2, Rate{"0.75", 1}}}}},
	}}
}

func TestBoundedAssessmentPricesResolvedProfile(t *testing.T) {
	ctx := context.Background()
	input := testInput()
	var runtime testAuthority
	config, err := runtime.Resolve(ctx, principal, resolution(input))
	if err != nil {
		t.Fatal(err)
	}
	config.Dependencies = append(config.Dependencies, ref("plugin"))
	config.Fences = append(config.Fences, Fence{ref("plugin"), "plugin-binding", 3})
	calls := 0
	assessment, err := NewBoundedAssessment(&assessmentFixture{}, pricingSourceFunc(func(_ context.Context, p Principal, in Input, c ConfigFacts) (PricingSnapshot, error) {
		calls++
		if p != principal || digest(in) != digest(input) || digest(c) != digest(config) {
			t.Fatal("pricing source did not receive the exact scope, task and profile")
		}
		s := pricingFixture(c)
		s.Resources = append(s.Resources, ResourcePricing{Fence: c.Fences[2], Free: true})
		// Snapshot ordering is independent of the effective config's stable order.
		s.Resources[0], s.Resources[2] = s.Resources[2], s.Resources[0]
		return s, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	out, err := assessment.Estimate(ctx, principal, input, config)
	if err != nil || len(out.Quotes) != 3 || out.Quotes[0].Units != "12" || out.Quotes[1].Units != "2" || out.Quotes[2].Units != "0" {
		t.Fatal(out, err)
	}
	config.Environment = "wrong-scope"
	_, err = assessment.Estimate(ctx, principal, input, config)
	expectErr(t, err, PolicyDown)
	if calls != 1 {
		t.Fatal("foreign profile reached pricing source")
	}
}

func TestPricingRejectsIncompleteOrStaleBounds(t *testing.T) {
	ctx := context.Background()
	in := testInput()
	var runtime testAuthority
	c, err := runtime.Resolve(ctx, principal, resolution(in))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		edit func(*PricingSnapshot)
	}{
		{"no price version", func(p *PricingSnapshot) { p.PriceVersion = "" }},
		{"unknown unit", func(p *PricingSnapshot) { p.Unit = "" }},
		{"stale binding", func(p *PricingSnapshot) { p.Resources[1].Fence.Generation++ }},
		{"wrong resource version", func(p *PricingSnapshot) { p.Resources[0].Fence.Resource.Version = "v2" }},
		{"missing resource", func(p *PricingSnapshot) { p.Resources = p.Resources[:1] }},
		{"duplicate resource", func(p *PricingSnapshot) { p.Resources[1] = p.Resources[0] }},
		{"unbounded model calls", func(p *PricingSnapshot) { p.Resources[0].Model.MaxCalls = 0 }},
		{"missing output price", func(p *PricingSnapshot) { p.Resources[0].Model.OutputRate.Units = "" }},
		{"missing output cap", func(p *PricingSnapshot) { p.Resources[0].Model.MaxOutputTokensPerCall = 0 }},
		{"unselected tool", func(p *PricingSnapshot) { p.Resources[1].Tools[0].Key = "write" }},
		{"unbounded tool calls", func(p *PricingSnapshot) { p.Resources[1].Tools[0].Pricing.MaxCalls = -1 }},
		{"fractional precision exceeded", func(p *PricingSnapshot) { p.Resources[1].Tools[0].Pricing.Rate.Units = "0.000000001" }},
		{"quota value overflow", func(p *PricingSnapshot) { p.Resources[0].Model.MaxCalls = math.MaxInt64 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := pricingFixture(c)
			tc.edit(&s)
			_, err := priceProfile(c, s)
			expectErr(t, err, PolicyDown)
		})
	}
	if _, err := NewBoundedAssessment(&assessmentFixture{}, nil); err == nil {
		t.Fatal("missing price source accepted")
	}
	a, err := NewBoundedAssessment(&assessmentFixture{}, pricingSourceFunc(func(context.Context, Principal, Input, ConfigFacts) (PricingSnapshot, error) {
		return PricingSnapshot{}, errors.New("price source offline")
	}))
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.Estimate(ctx, principal, in, c)
	expectErr(t, err, PolicyDown)
}

func TestQuoteTaskDispatch(t *testing.T) {
	ctx := context.Background()
	in := testInput()
	var runtime testAuthority
	facts, err := runtime.Resolve(ctx, principal, resolution(in))
	if err != nil {
		t.Fatal(err)
	}
	// An accepted task outlives the preview TTL. The current pricing snapshot,
	// not the historical preview expiry, governs a new physical dispatch.
	c := Config{Ref: Ref{ID: "config", Version: "v1"}, ConfigFacts: facts, Expires: time.Now().Add(-time.Minute)}
	c.Ref.Digest = configDigest(principal, c)
	snapshot := pricingFixture(facts)
	snapshot.ValidUntil = time.Now().Add(time.Minute)
	source := pricingSourceFunc(func(context.Context, Principal, Input, ConfigFacts) (PricingSnapshot, error) { return snapshot, nil })
	model, tool := facts.Fences[0], facts.Fences[1]
	q, err := QuoteTaskDispatch(ctx, source, principal, in, c, model, facts.LogicalModel, "", 600, 400)
	if err != nil || q.Units != 3 || q.MaxCalls != 3 || q.PriceVersion != "rate-v1" {
		t.Fatal(q, err)
	}
	q, err = QuoteTaskDispatch(ctx, source, principal, in, c, tool, "", "read", 0, 0)
	if err != nil || q.Units != 1 || q.MaxCalls != 2 {
		t.Fatal(q, err)
	}
	for _, tc := range []struct {
		fence         Fence
		model, tool   string
		input, output int64
	}{
		{model, facts.LogicalModel, "", 1001, 400},
		{model, facts.LogicalModel, "", 1000, 501},
		{model, facts.LogicalModel, "", 1000, 0},
		{model, "other-model", "", 1000, 500},
		{tool, "", "write", 0, 0},
		{tool, "", "read", 1, 0},
	} {
		_, err = QuoteTaskDispatch(ctx, source, principal, in, c, tc.fence, tc.model, tc.tool, tc.input, tc.output)
		expectErr(t, err, Forbidden)
	}
	tampered := c
	tampered.Ref.Digest = ref("invalid").Digest
	_, err = QuoteTaskDispatch(ctx, source, principal, in, tampered, model, facts.LogicalModel, "", 1000, 500)
	expectErr(t, err, PolicyDown)
	snapshot.ValidUntil = time.Now().Add(-time.Second)
	_, err = QuoteTaskDispatch(ctx, source, principal, in, c, model, facts.LogicalModel, "", 1000, 500)
	expectErr(t, err, Conflict)
}

func TestChargeRoundsUpEachCall(t *testing.T) {
	amount, ok := charge(Rate{"0.00000001", 3}, 1, 4)
	if !ok || amount.String() != "4" {
		t.Fatal(amount, ok)
	}
}
