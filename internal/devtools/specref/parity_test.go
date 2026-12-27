package specref

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// parityReference is a reference with five tags and an untagged operation.
const parityReference = `openapi: 3.0.3
paths:
  /stacks:
    parameters: [{name: search, in: query}]
    get:
      operationId: stacks
      tags: [Stacks]
      x-graphql: {field: stacks, type: Query}
    post: {operationId: stackCreate, tags: [Stacks], x-graphql: {field: stackCreate, type: Mutation}}
  /stacks/{id}:
    get: {operationId: stack, tags: [Stacks], x-graphql: {field: stack, type: Query}}
    delete: {operationId: stackDelete, tags: [Stacks]}
  /stack/{id}/lock:
    post: {operationId: stackLock, tags: [Stacks]}
  /stacks/{id}/outputs:
    get: {operationId: stackOutputs, tags: [Stacks], x-graphql: {field: outputs, type: Stack}}
  /contexts:
    get: {operationId: contexts, tags: [Contexts]}
  /account/spacelift-thing:
    get: {operationId: spaceliftThing, tags: [Account]}
  /policies/{id}/simulate:
    post: {operationId: policySimulate, tags: [Policies]}
  /sessions:
    delete: {operationId: sessionDeleteAll}
`

// parityServed covers every outcome against parityReference with
// parityRegisters: stacks, stackCreate and stack served, with the
// conventions' parameters and a renamed path parameter; stackDelete and
// stackLock served with a recorded divergence; spaceliftThing renamed;
// stackOutputs, contexts and sessionDeleteAll missing; policySimulate
// superseded; and two infraweave-only operations.
const parityServed = `openapi: 3.0.3
components:
  parameters:
    Cursor: {name: cursor, in: query}
    Limit: {name: limit, in: query}
paths:
  /stacks:
    parameters: [{name: search, in: query}]
    summary: path-level members are not operations
    get:
      operationId: stacks
      tags: [Stacks]
      parameters: [{$ref: '#/components/parameters/Cursor'}, {$ref: '#/components/parameters/Limit'}]
      x-infraweave-divergence: [cursor-pagination, rate-limit]
    post:
      operationId: stackCreate
      tags: [Stacks]
      parameters: [{name: Idempotency-Key, in: header}]
      x-infraweave-divergence: [idempotency-key, rate-limit]
  /stacks/{stackId}:
    get: {operationId: stack, tags: [Stacks]}
    delete: {operationId: stackDelete, tags: [Stacks], x-infraweave-divergence: [soft-delete]}
  /stacks/{stackId}/lock:
    post: {operationId: stackLock, tags: [Stacks], x-infraweave-divergence: [path, rate-limit]}
  /account/thing:
    get: {operationId: thing, tags: [Account]}
  /organizations:
    get: {operationId: organizations, tags: [Organization]}
  /livez:
    get: {operationId: livez}
`

const (
	parityRenames = `{"records": [
  {"kind": "identifier", "reference": "spaceliftThing", "infraweave": "thing"},
  {"kind": "identifier", "reference": "/spacelift-thing", "infraweave": "/thing"},
  {"kind": "identifier", "reference": "/spacelift", "infraweave": "/infraweave"},
  {"kind": "identifier", "reference": "stacks", "infraweave": "x", "schema": "Stack"},
  {"kind": "identifier", "reference": "spacelift_*", "infraweave": "infraweave_*"},
  {"kind": "concept", "reference": "root", "infraweave": "top"}]}`
	paritySupersessions = `{"records": [
  {"id": "SUP-98", "treatment": "superseded", "operations": ["flows:stacks"]},
  {"id": "SUP-99", "treatment": "superseded", "operations": ["deploy:policySimulate"]},
  {"id": "DEP-01", "treatment": "served"}]}`
)

func parityRegisters(t *testing.T) *ParityRegisters {
	t.Helper()
	reg, err := ReadParityRegisters([]byte(parityRenames), []byte(paritySupersessions), "deploy")
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

func compare(t *testing.T, served string) *ParityReport {
	t.Helper()
	r, err := compareParity(ParityInput{
		Reference: []byte(parityReference), Served: []byte(served), Registers: parityRegisters(t),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func compareFixture(t *testing.T) *ParityReport { t.Helper(); return compare(t, parityServed) }

func ids(ops []ParityOperation) []string {
	out := make([]string, 0, len(ops))
	for _, o := range ops {
		out = append(out, o.OperationID)
	}
	return out
}

// outcomes maps each reference operationId of r to its outcome.
func outcomes(r *ParityReport) map[string]Outcome {
	out := map[string]Outcome{}
	for _, t := range r.Tags {
		for _, op := range t.Operations {
			out[op.Reference.OperationID] = op.Outcome
		}
	}
	return out
}

func TestUnitParityCompare(t *testing.T) {
	r := compareFixture(t)
	want := map[string]Outcome{
		"stacks":           OutcomeServed,
		"stackCreate":      OutcomeServed,
		"stack":            OutcomeServed,
		"stackDelete":      OutcomeDivergent,
		"stackLock":        OutcomeDivergent,
		"spaceliftThing":   OutcomeDivergent,
		"stackOutputs":     OutcomeMissing,
		"contexts":         OutcomeMissing,
		"sessionDeleteAll": OutcomeMissing,
		"policySimulate":   OutcomeSuperseded,
	}
	if d := cmp.Diff(want, outcomes(r)); d != "" {
		t.Errorf("outcomes (-want +got):\n%s", d)
	}
	if len(r.Failures) != 0 {
		t.Errorf("failures: %q", r.Failures)
	}
	tags := make([]string, 0, len(r.Tags))
	only := make([]string, 0, len(r.Tags))
	for _, tp := range r.Tags {
		tags = append(tags, tp.Tag)
		only = append(only, ids(tp.Only)...)
	}
	wantTags := []string{"Account", "Contexts", OrganizationTag, "Policies", "Stacks", Untagged}
	if !slices.Equal(tags, wantTags) {
		t.Errorf("tags %q, want %q", tags, wantTags)
	}
	if !slices.Equal(only, []string{"organizations", "livez"}) {
		t.Errorf("infraweave-only %q", only)
	}
	thing, _ := r.Operation("spaceliftThing")
	if d := cmp.Diff([]string{DivergenceOperationID, DivergencePath}, thing.Differences); d != "" {
		t.Errorf("rename differences (-want +got):\n%s", d)
	}
	sup, _ := r.Operation("policySimulate")
	if sup.Supersession != "SUP-99" || sup.Served != nil {
		t.Errorf("policySimulate = %+v", sup)
	}
	if _, ok := r.Operation("absent"); ok {
		t.Error("found an operation the reference lacks")
	}
	c := r.Counts()
	wantCounts := ParityCounts{Reference: 10, Only: 2, By: map[Outcome]int{
		OutcomeServed: 3, OutcomeDivergent: 3, OutcomeSuperseded: 1, OutcomeMissing: 3,
	}}
	if d := cmp.Diff(wantCounts, c); d != "" {
		t.Errorf("counts (-want +got):\n%s", d)
	}
}

// TestUnitParityFailures proves each parity failure rule over an edit of
// the served fixture.
//
// ref: decision 0016
func TestUnitParityFailures(t *testing.T) {
	for _, tc := range []struct {
		name, old, new string
		outcome        map[string]Outcome
		want           []string
	}{
		{
			name: "unrecorded path",
			old:  "x-infraweave-divergence: [path, rate-limit]",
			new:  "x-infraweave-divergence: [rate-limit]",
			want: []string{"Stacks: stackLock (POST /stack/{id}/lock) is served as stackLock " +
				"(POST /stacks/{stackId}/lock), and differs in path without recording it in x-infraweave-divergence"},
		},
		{
			name: "unrecorded method",
			old:  "delete: {operationId: stackDelete",
			new:  "post: {operationId: stackDelete",
			want: []string{"Stacks: stackDelete (DELETE /stacks/{id}) is served as stackDelete " +
				"(POST /stacks/{stackId}), and differs in method without recording it in x-infraweave-divergence"},
		},
		{
			name: "dropped parameter",
			old:  "    parameters: [{name: search, in: query}]\n    summary",
			new:  "    summary",
			want: []string{
				"Stacks: stackCreate (POST /stacks) is served as stackCreate (POST /stacks), " +
					"and differs in parameter:search without recording it in x-infraweave-divergence",
				"Stacks: stacks (GET /stacks) is served as stacks (GET /stacks), " +
					"and differs in parameter:search without recording it in x-infraweave-divergence",
			},
		},
		{
			name: "parameter made required",
			old:  "parameters: [{$ref: '#/components/parameters/Cursor'}",
			new:  "parameters: [{name: search, in: query, required: true}, {$ref: '#/components/parameters/Cursor'}",
			want: []string{"Stacks: stacks (GET /stacks) is served as stacks (GET /stacks), " +
				"and differs in parameter:search without recording it in x-infraweave-divergence"},
		},
		{
			name: "convention parameter without its convention",
			old:  "x-infraweave-divergence: [cursor-pagination, rate-limit]",
			new:  "x-infraweave-divergence: [rate-limit]",
			want: []string{"Stacks: stacks (GET /stacks) is served as stacks (GET /stacks), " +
				"and differs in parameter:cursor, parameter:limit without recording it in x-infraweave-divergence"},
		},
		{
			name: "recorded parameter",
			old: "parameters: [{$ref: '#/components/parameters/Cursor'}, {$ref: '#/components/parameters/Limit'}]\n" +
				"      x-infraweave-divergence: [cursor-pagination, rate-limit]",
			new: "parameters: [{name: search, in: query, required: true}, {$ref: '#/components/parameters/Cursor'}, " +
				"{$ref: '#/components/parameters/Limit'}]\n" +
				"      x-infraweave-divergence: [cursor-pagination, rate-limit, parameter:search]",
			outcome: map[string]Outcome{"stacks": OutcomeDivergent},
		},
		{
			name: "stale record",
			old:  "get: {operationId: stack, tags: [Stacks]}",
			new:  "get: {operationId: stack, tags: [Stacks], x-infraweave-divergence: [path, parameter:x]}",
			want: []string{"Stacks: stack (GET /stacks/{id}) is served as stack (GET /stacks/{stackId}), " +
				"and its x-infraweave-divergence records path, parameter:x, which it does not differ in"},
		},
		{
			name: "renamed beyond the rename table",
			old:  "/account/thing:",
			new:  "/accounts/thing:",
			want: []string{"Account: spaceliftThing (GET /account/spacelift-thing) is served as thing " +
				"(GET /accounts/thing), and differs in path without recording it in x-infraweave-divergence"},
		},
		{
			name:    "renamed operation served under its reference name",
			old:     "operationId: thing,",
			new:     "operationId: spaceliftThing,",
			outcome: map[string]Outcome{"spaceliftThing": OutcomeDivergent},
		},
		{
			name: "served superseded operation",
			old:  "  /livez:\n",
			new:  "  /policies/{policyId}/simulate:\n    post: {operationId: policySimulate, tags: [Policies]}\n  /livez:\n",
			want: []string{"Policies: policySimulate (POST /policies/{id}/simulate) is superseded by SUP-99, " +
				"and is served as policySimulate (POST /policies/{policyId}/simulate)"},
			outcome: map[string]Outcome{"policySimulate": OutcomeSuperseded},
		},
		{
			name:    "served operation removed",
			old:     "    get: {operationId: stack, tags: [Stacks]}\n",
			new:     "",
			outcome: map[string]Outcome{"stack": OutcomeMissing},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(parityServed, tc.old) {
				t.Fatalf("the fixture lacks %q", tc.old)
			}
			r := compare(t, strings.Replace(parityServed, tc.old, tc.new, 1))
			if d := cmp.Diff(tc.want, r.Failures); d != "" {
				t.Errorf("failures (-want +got):\n%s", d)
			}
			got := outcomes(r)
			for id, o := range tc.outcome {
				if got[id] != o {
					t.Errorf("%s is %s, want %s", id, got[id], o)
				}
			}
			if len(tc.want) > 0 && !strings.Contains(r.Text(), "failure: "+tc.want[0]+"\n") {
				t.Errorf("text lacks the failure:\n%s", r.Text())
			}
		})
	}
}

func TestUnitParityRenamePath(t *testing.T) {
	reg := parityRegisters(t)
	for in, want := range map[string]string{
		"/account/spacelift-thing":       "/account/thing",
		"/spacelift/x":                   "/infraweave/x",
		"/spacelift":                     "/infraweave",
		"/spacelift-intelligence":        "/spacelift-intelligence",
		"/a/spacelift-thing/b/spacelift": "/a/thing/b/infraweave",
		"/stacks":                        "/stacks",
	} {
		if got := reg.renamePath(in); got != want {
			t.Errorf("renamePath(%q) = %q, want %q", in, got, want)
		}
	}
	if reg.renameID("stacks") != "stacks" {
		t.Error("a rename scoped to a schema renamed an operationId")
	}
}

func TestUnitParityText(t *testing.T) {
	r := compareFixture(t)
	golden(t, "parity.txt", []byte(r.Text()+r.Listing()))
}

// parityReasons are the reasons a fixture's baseline may give.
func parityReasons(t *testing.T) *ParityReasons {
	t.Helper()
	p, err := ReadParityReasons([]byte(parityPlan), []byte(parityDeviations), []byte(paritySupersessions))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

const (
	parityPlan = `
| Phase | Status |
| ----- | ------ |
| P1 Foundations | Done |
| P18b Usage | Not started |
`
	parityDeviations = `{"records": [{"id": "DV-001"}]}`
)

// acceptedFixture is a baseline that accepts what compareFixture lacks.
func acceptedFixture(t *testing.T) *ParityBaseline {
	t.Helper()
	b := compareFixture(t).Baseline(nil)
	if len(b.Accepted) != 1 || b.Accepted[0].Reason != "" {
		t.Fatalf("a first baseline is %+v", b.Accepted)
	}
	b.Accepted[0].Reason = "P18b"
	return b
}

func TestUnitParityBaselineRoundTrip(t *testing.T) {
	b := acceptedFixture(t)
	b.Accepted[0].Note = "Waits on <PD-99> & more."
	golden(t, "parity-baseline.json", b.JSON())
	back, err := ReadParityBaseline(b.JSON())
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(b, back); diff != "" {
		t.Errorf("round trip (-wrote +read):\n%s", diff)
	}
	if d := compareFixture(t).Diff(b, parityReasons(t)); !d.Clean() || d.Text() != "The baseline accepts the report exactly.\n" {
		t.Errorf("the baseline: %s", d.Text())
	}
}

func TestUnitParityDiff(t *testing.T) {
	r := compareFixture(t)
	list := func(id string) func(*ParityBaseline) {
		return func(b *ParityBaseline) { b.Accepted[0].Operations = append(b.Accepted[0].Operations, id) }
	}
	reason := func(why string) func(*ParityBaseline) {
		return func(b *ParityBaseline) {
			b.Accepted[0].Operations = []string{"sessionDeleteAll", "stackOutputs"}
			b.Accepted = append(b.Accepted, AcceptedGaps{Reason: why, Operations: []string{"contexts"}})
		}
	}
	for _, tc := range []struct {
		name string
		edit func(b *ParityBaseline)
		want ParityDiff
	}{
		{"missing operation not listed", func(b *ParityBaseline) {
			b.Accepted[0].Operations = []string{"sessionDeleteAll", "stackOutputs"}
		}, ParityDiff{Regressions: []string{
			"Contexts: contexts (GET /contexts) is missing, and the baseline does not list it",
		}}},
		{"served operation listed", list("stacks"), ParityDiff{Improvements: []string{
			"Stacks: stacks is listed as missing, and is served now",
		}}},
		{"divergent operation listed", list("stackLock"), ParityDiff{Improvements: []string{
			"Stacks: stackLock is listed as missing, and is served with divergence now",
		}}},
		{"superseded operation listed", list("policySimulate"), ParityDiff{Improvements: []string{
			"Policies: policySimulate is listed as missing, and is superseded now",
		}}},
		{"operation the reference lacks", list("gone"), ParityDiff{Improvements: []string{
			"gone is listed as missing, and is no operation that lacks a handler now",
		}}},
		{"field that is no gap", func(b *ParityBaseline) {
			b.Accepted[0].ResponseFields = []string{"Stack.id"}
		}, ParityDiff{Improvements: []string{"response field Stack.id is listed, and is no gap now"}}},
		{"a phase", reason("P18b"), ParityDiff{}},
		{"a deviation", reason("DV-001"), ParityDiff{}},
		{"a supersession", reason("SUP-99"), ParityDiff{}},
		{"no reason", reason(""), ParityDiff{Refusals: []string{
			"operation contexts is accepted for nothing: its group gives no reason",
		}}},
		{"a finished phase", reason("P1"), ParityDiff{Refusals: []string{
			"operation contexts is accepted for nothing: P1 is done",
		}}},
		{"a phase the plan lacks", reason("P99"), ParityDiff{Refusals: []string{
			"operation contexts is accepted for nothing: the plan has no phase P99",
		}}},
		{"a record that supersedes nothing", reason("DEP-01"), ParityDiff{Refusals: []string{
			"operation contexts is accepted for nothing: DEP-01 is no phase, deviation or supersession",
		}}},
		{"deprecated and not marked so", reason(ReasonDeprecated), ParityDiff{Refusals: []string{
			"operation contexts is accepted as deprecated, and the reference does not mark it so",
		}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := acceptedFixture(t)
			tc.edit(b)
			d := r.Diff(b, parityReasons(t))
			if diff := cmp.Diff(tc.want, d); diff != "" {
				t.Errorf("diff (-want +got):\n%s", diff)
			}
			text := d.Text()
			for prefix, lines := range map[string][]string{
				"regression: ": tc.want.Regressions, "refused: ": tc.want.Refusals,
				"improvement (apply with make parity-baseline): ": tc.want.Improvements,
			} {
				for _, s := range lines {
					if !strings.Contains(text, prefix+s+"\n") {
						t.Errorf("text lacks %q:\n%s", prefix+s, text)
					}
				}
			}
		})
	}
}

// TestUnitParityBaselineRewrite proves a rewrite keeps each open gap under
// its reason and drops the closed ones.
func TestUnitParityBaselineRewrite(t *testing.T) {
	prev := &ParityBaseline{Accepted: []AcceptedGaps{
		{Reason: "DV-001", Note: "Kept.", Operations: []string{"stackOutputs", "stacks"}},
		{Reason: "P18b", Operations: []string{"stackLock"}},
	}, Constant: map[string]string{"Stack.id": "Closed."}}
	want := &ParityBaseline{Accepted: []AcceptedGaps{
		{Reason: "DV-001", Note: "Kept.", Operations: []string{"stackOutputs"}},
		{Operations: []string{"contexts", "sessionDeleteAll"}},
	}}
	got := compareFixture(t).Baseline(prev)
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("rewritten baseline (-want +got):\n%s", d)
	}
}

func TestUnitParityErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		reference, served string
		want              error
	}{
		"reference not YAML": {"paths: [", parityServed, nil},
		"served not YAML":    {parityReference, "paths: [", nil},
		"no operationId":     {parityReference, "paths: {/x: {get: {tags: [A]}}}", ErrNoOperationID},
		"operationId twice": {
			"paths: {/x: {get: {operationId: a}}, /y: {get: {operationId: a}}}",
			parityServed,
			ErrDuplicateOp,
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := compareParity(ParityInput{Reference: []byte(tc.reference), Served: []byte(tc.served)}, nil)
			if err == nil {
				t.Fatal("compared")
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Errorf("error %v, want %v", err, tc.want)
			}
		})
	}
	for name, data := range map[string]string{
		"not JSON":              "{",
		"unknown member":        `{"accepted": [], "moved": []}`,
		"listed twice":          `{"accepted": [{"operations": ["a"]}, {"operations": ["a"]}]}`,
		"constant and accepted": `{"accepted": [{"unsetFields": ["A.b"]}], "constant": {"A.b": "x"}}`,
		"wrong type":            `{"accepted": {}}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ReadParityBaseline([]byte(data)); !errors.Is(err, ErrBaseline) {
				t.Errorf("error %v, want ErrBaseline", err)
			}
		})
	}
	for name, tc := range map[string][2]string{
		"renames not JSON":       {"{", "{}"},
		"supersessions not JSON": {"{}", "{"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ReadParityRegisters(
				[]byte(tc[0]),
				[]byte(tc[1]),
				"deploy",
			); !errors.Is(
				err,
				ErrRegister,
			) {
				t.Errorf("error %v, want ErrRegister", err)
			}
		})
	}
}

func TestUnitParityReasonErrors(t *testing.T) {
	for name, tc := range map[string][3]string{
		"plan without statuses":  {"# Plan", "{}", "{}"},
		"deviations not JSON":    {parityPlan, "{", "{}"},
		"supersessions not JSON": {parityPlan, "{}", "{"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ReadParityReasons([]byte(tc[0]), []byte(tc[1]), []byte(tc[2]))
			if !errors.Is(err, ErrRegister) {
				t.Errorf("error %v, want ErrRegister", err)
			}
		})
	}
}

func parityFiles(t *testing.T) ParityFiles {
	t.Helper()
	dir := t.TempDir()
	f := ParityFiles{
		Reference:     filepath.Join(dir, "reference.yaml"),
		Served:        filepath.Join(dir, "served.yaml"),
		Baseline:      filepath.Join(dir, "baseline.json"),
		Renames:       filepath.Join(dir, "renames.json"),
		Supersessions: filepath.Join(dir, "supersessions.json"),
		Plan:          filepath.Join(dir, "plan.md"),
		Deviations:    filepath.Join(dir, "deviations.json"),
		Product:       Deploy,
	}
	for p, data := range map[string]string{
		f.Reference:     parityReference,
		f.Served:        parityServed,
		f.Renames:       parityRenames,
		f.Supersessions: paritySupersessions,
		f.Plan:          parityPlan,
		f.Deviations:    parityDeviations,
	} {
		writeFile(t, p, data)
	}
	return f
}

func TestUnitParityFiles(t *testing.T) {
	f := parityFiles(t)
	res, err := ParityCheck(f)
	if err != nil {
		t.Fatal(err)
	}
	// With no baseline file yet, every missing operation is a regression.
	if len(res.Diff.Regressions) != 3 || len(res.Baseline.Accepted) != 0 || res.Passed() {
		t.Errorf("without a baseline: %+v", res.Diff)
	}
	b, err := WriteParityBaseline(f)
	if err != nil {
		t.Fatal(err)
	}
	if res, err = ParityCheck(f); err != nil || res.Passed() || len(res.Diff.Refusals) != 3 {
		t.Fatalf("a written baseline passes before it gives reasons: %v %+v", err, res)
	}
	b.Accepted[0].Reason = "P18b"
	writeFile(t, f.Baseline, string(b.JSON()))
	if res, err = ParityCheck(f); err != nil || !res.Passed() {
		t.Fatalf("after giving the reason: %v %+v", err, res)
	}
	// Without the registers, the rename is missing and the supersession
	// served nowhere is missing too.
	f.Renames, f.Supersessions = "", ""
	if res, err = ParityCheck(f); err != nil || res.Passed() ||
		outcomes(res.Report)["spaceliftThing"] != OutcomeMissing ||
		outcomes(res.Report)["policySimulate"] != OutcomeMissing {
		t.Errorf("without registers: %v %+v", err, res)
	}
}

func TestUnitParityFilesErrors(t *testing.T) {
	for name, edit := range map[string]func(f *ParityFiles){
		"no reference":       func(f *ParityFiles) { f.Reference += ".absent" },
		"no served document": func(f *ParityFiles) { f.Served += ".absent" },
		"no renames":         func(f *ParityFiles) { f.Renames += ".absent" },
		"no supersessions":   func(f *ParityFiles) { f.Supersessions += ".absent" },
		"no plan":            func(f *ParityFiles) { f.Plan += ".absent" },
		"no introspection":   func(f *ParityFiles) { f.Introspection = f.Plan + ".absent" },
		"no source":          func(f *ParityFiles) { f.Source = filepath.Dir(f.Plan) },
		"invalid plan":       func(f *ParityFiles) { writeFile(t, f.Plan, "") },
		"invalid schema":     func(f *ParityFiles) { f.Introspection = f.Plan },
		"invalid renames":    func(f *ParityFiles) { writeFile(t, f.Renames, "{") },
		"invalid served":     func(f *ParityFiles) { f.Served = f.Baseline; writeFile(t, f.Baseline, "paths: [") },
		"baseline a directory": func(f *ParityFiles) {
			f.Baseline = filepath.Dir(f.Baseline)
		},
		"invalid baseline": func(f *ParityFiles) { writeFile(t, f.Baseline, "{") },
	} {
		t.Run(name, func(t *testing.T) {
			f := parityFiles(t)
			edit(&f)
			if _, err := ParityCheck(f); err == nil {
				t.Error("ParityCheck passed")
			}
			if _, err := WriteParityBaseline(f); err == nil {
				t.Error("WriteParityBaseline passed")
			}
		})
	}
	t.Run("unwritable baseline", func(t *testing.T) {
		f := parityFiles(t)
		f.Baseline = filepath.Join(f.Baseline, "nested.json")
		if _, err := WriteParityBaseline(f); err == nil {
			t.Error("wrote under a missing directory")
		}
	})
}

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), filePerm); err != nil {
		t.Fatal(err)
	}
}

// TestUnitParityDesigned proves an x-upstream: none operation is
// infraweave-only even at a reference route or under a reference
// operationId, leaving the reference operation missing.
func TestUnitParityDesigned(t *testing.T) {
	served := `openapi: 3.0.3
paths:
  /contexts:
    get: {operationId: contextsDesigned, tags: [Contexts], x-upstream: none}
  /sessions:
    delete: {operationId: sessionDeleteAll, x-upstream: none}
`
	r := compare(t, served)
	got := outcomes(r)
	if got["contexts"] != OutcomeMissing || got["sessionDeleteAll"] != OutcomeMissing {
		t.Errorf("outcomes %v", got)
	}
	var only []ParityOperation
	for _, tp := range r.Tags {
		only = append(only, tp.Only...)
	}
	if len(only) != 2 || !only[0].Designed || !only[1].Designed {
		t.Errorf("infraweave-only %+v", only)
	}
}

// TestUnitProductParity proves each product compares only the served
// operations under its own tags, so neither reports the other's as
// infraweave-only.
func TestUnitProductParity(t *testing.T) {
	reference := `openapi: 3.0.3
paths:
  /flows/projects:
    get: {operationId: listProjects, tags: [Flows Projects]}
`
	served := `openapi: 3.0.3
paths:
  /flows/projects:
    get: {operationId: listProjects, tags: [Flows Projects]}
  /flows/members:
    get: {operationId: listMembers, tags: [Flows Members], x-upstream: none}
  /flows-integration:
    get: {operationId: flowsIntegration, tags: [Flows]}
  /stacks:
    get: {operationId: stacks, tags: [Stacks]}
  /livez:
    get: {operationId: livez}
`
	for _, tc := range []struct {
		p            Product
		served, only []string
	}{
		{Flows, []string{"listProjects"}, []string{"listMembers"}},
		{Deploy, nil, []string{"flowsIntegration", "livez", "stacks"}},
		{Product{}, []string{"listProjects"}, []string{"flowsIntegration", "listMembers", "livez", "stacks"}},
	} {
		r, err := tc.p.Parity(ParityInput{Reference: []byte(reference), Served: []byte(served)})
		if err != nil {
			t.Fatal(err)
		}
		var got, only []string
		for _, tp := range r.Tags {
			for _, op := range tp.Operations {
				if op.Outcome == OutcomeServed {
					got = append(got, op.Reference.OperationID)
				}
			}
			only = append(only, ids(tp.Only)...)
		}
		slices.Sort(only)
		if d := cmp.Diff(tc.served, got); d != "" {
			t.Errorf("%q served (-want +got):\n%s", tc.p.Name, d)
		}
		if d := cmp.Diff(tc.only, only); d != "" {
			t.Errorf("%q infraweave-only (-want +got):\n%s", tc.p.Name, d)
		}
	}
}
