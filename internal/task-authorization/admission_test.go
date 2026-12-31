package taskauthorization

import (
	"context"
	"errors"
	"slices"
	"testing"
)

type materialReader func(context.Context, Scope, string, []Ref) ([]MaterialEvidence, error)

func (f materialReader) CheckMaterials(ctx context.Context, p Scope, project string, refs []Ref) (
	[]MaterialEvidence, error,
) {
	return f(ctx, p, project, refs)
}

func TestAdmissionEligibility(t *testing.T) {
	for _, tc := range []struct {
		name  string
		facts EligibilityEvidence
		want  Decision
	}{
		{"known permit", EligibilityEvidence{[]string{"BACKGROUND"}, false, true}, Decision{Allow, Eligible}},
		{"blocked", EligibilityEvidence{[]string{"BACKGROUND"}, true, false}, Decision{Deny, Ineligible}},
		{"mode denied", EligibilityEvidence{[]string{"LOCAL"}, false, true}, Decision{Deny, Ineligible}},
		{"known empty modes", EligibilityEvidence{[]string{}, false, true}, Decision{Deny, Ineligible}},
		{"unknown modes", EligibilityEvidence{nil, false, true}, Decision{}},
		{"unknown groups", EligibilityEvidence{[]string{"BACKGROUND"}, false, false}, Decision{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := decideEligibility("BACKGROUND", tc.facts); got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestAdmissionMaterialEvidence(t *testing.T) {
	a, b := Ref{"a", "v1", "digest-a"}, Ref{"b", "v1", "digest-b"}
	stale, wrong := b, b
	stale.Version, wrong.Digest = "v2", "other"
	for _, tc := range []struct {
		name     string
		evidence []MaterialEvidence
		want     Decision
	}{
		{"complete", []MaterialEvidence{{b, true}, {a, true}}, Decision{Allow, Eligible}},
		{"denied", []MaterialEvidence{{a, false}, {b, true}}, Decision{Deny, MaterialUnavailable}},
		{"partial", []MaterialEvidence{{a, false}}, Decision{}},
		{"duplicate", []MaterialEvidence{{a, true}, {a, true}}, Decision{}},
		{"wrong version", []MaterialEvidence{{a, false}, {stale, true}}, Decision{}},
		{"wrong digest", []MaterialEvidence{{a, true}, {wrong, true}}, Decision{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, expected := distinctMaterials([]Ref{a, b, a})
			if got := decideMaterials(expected, tc.evidence); got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestAdmissionReadsCurrentFacts(t *testing.T) {
	p := Scope{"tenant", "test", "employee", "device", "lane"}
	r := Ref{"material", "v1", "digest"}
	req := AdmissionRequest{p, "project", "BACKGROUND", []Ref{r, r}}
	facts := EligibilityEvidence{[]string{"BACKGROUND"}, false, true}
	upstream := errors.New("owner unavailable")
	for _, tc := range []struct {
		name    string
		visible bool
		mutate  bool
		cancel  bool
		err     error
		want    Decision
		wantErr error
	}{
		{name: "permit", visible: true, want: Decision{Allow, Eligible}},
		{name: "revoked", want: Decision{Deny, MaterialUnavailable}},
		{name: "outage", err: upstream, wantErr: upstream},
		{name: "cancelled positive", visible: true, cancel: true, wantErr: ErrEvidenceUnavailable},
		{name: "modified reference", visible: true, mutate: true, wantErr: ErrEvidenceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			reader := materialReader(func(_ context.Context, scope Scope, project string, refs []Ref) (
				[]MaterialEvidence, error,
			) {
				if scope != p || project != req.Project || !slices.Equal(refs, []Ref{r}) {
					t.Fatal("incorrect request scope or refs")
				}
				if tc.cancel {
					cancel()
				}
				if tc.mutate {
					refs[0].Version = "v2"
				}
				return []MaterialEvidence{{refs[0], tc.visible}}, tc.err
			})
			admission, err := NewAdmission(reader)
			if err != nil {
				t.Fatal(err)
			}
			got, err := admission.Evaluate(ctx, req, facts)
			if got != tc.want || !errors.Is(err, tc.wantErr) {
				t.Fatalf("got %+v %v; want %+v %v", got, err, tc.want, tc.wantErr)
			}
		})
	}
}

func TestAdmissionSkipsUnneededMaterialReads(t *testing.T) {
	for _, tc := range []struct {
		name   string
		facts  EligibilityEvidence
		change func(*AdmissionRequest)
		want   Outcome
	}{
		{"blocked", EligibilityEvidence{[]string{"BACKGROUND"}, true, true}, nil, Deny},
		{"unknown groups", EligibilityEvidence{[]string{"BACKGROUND"}, false, false}, nil, Undetermined},
		{"no material", EligibilityEvidence{[]string{"BACKGROUND"}, false, true},
			func(r *AdmissionRequest) { r.Materials = nil }, Allow},
		{"missing scope", EligibilityEvidence{[]string{"BACKGROUND"}, false, true},
			func(r *AdmissionRequest) { r.Subject.Employee = "" }, Undetermined},
		{"missing digest", EligibilityEvidence{[]string{"BACKGROUND"}, false, true},
			func(r *AdmissionRequest) { r.Materials[0].Digest = "" }, Undetermined},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, err := NewAdmission(materialReader(func(context.Context, Scope, string, []Ref) (
				[]MaterialEvidence, error,
			) {
				t.Fatal("unexpected material query")
				return nil, nil
			}))
			if err != nil {
				t.Fatal(err)
			}
			req := AdmissionRequest{Scope{"t", "e", "u", "d", "l"}, "", "BACKGROUND", []Ref{{"m", "v", "d"}}}
			if tc.change != nil {
				tc.change(&req)
			}
			decision, err := a.Evaluate(context.Background(), req, tc.facts)
			if decision.Outcome != tc.want || (err != nil) != (tc.want == Undetermined) {
				t.Fatal(decision, err)
			}
		})
	}
}

func TestAdmissionDoesNotCachePermit(t *testing.T) {
	for _, tc := range []struct {
		name string
		want Decision
	}{
		{"revocation", Decision{Deny, MaterialUnavailable}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			visible, calls := true, 0
			a, err := NewAdmission(materialReader(func(_ context.Context, _ Scope, _ string, refs []Ref) (
				[]MaterialEvidence, error,
			) {
				calls++
				return []MaterialEvidence{{refs[0], visible}}, nil
			}))
			if err != nil {
				t.Fatal(err)
			}
			req := AdmissionRequest{Scope{"t", "e", "u", "d", "l"}, "", "BACKGROUND", []Ref{{"m", "v", "d"}}}
			facts := EligibilityEvidence{[]string{"BACKGROUND"}, false, true}
			if decision, err := a.Evaluate(context.Background(), req, facts); err != nil || decision.Outcome != Allow {
				t.Fatal(decision, err)
			}
			visible = false
			decision, err := a.Evaluate(context.Background(), req, facts)
			if err != nil || decision != tc.want || calls != 2 {
				t.Fatal(decision, err, calls)
			}
		})
	}
}
