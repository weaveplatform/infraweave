package dependencies

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/expr"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// referenceRegistry is an expression registry with the output-reference
// surface as the stacks domain declares it.
func referenceRegistry(t *testing.T) *expr.Registry {
	t.Helper()
	r, err := expr.NewRegistry(expr.Defaults(), expr.Surface{
		Name: stacksapi.ReferenceSurface,
		Variables: []expr.Variable{
			{Name: stacksapi.ReferenceValue},
			{Name: stacksapi.ReferenceOutputs, Schema: json.RawMessage(`{"type": "object"}`)},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func digest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func reference(output, input string, expression string) stacksapi.Reference {
	r := stacksapi.Reference{ID: kernel.NewULID(), OutputName: output, InputName: input, AddedAt: time.Unix(1, 0)}
	if expression != "" {
		r.Expression = &expression
	}
	return r
}

// TestUnitGatesCompareAnExpressionsResult moves a dependant on when an
// upstream apply changed an output and its reference expression's result
// differs from what the stack's last finished run received, and skips it
// when the result is the same even though the output changed. A missing
// output, a sensitive result, an expression that fails, a stack that never
// finished and no recorded digest all move it on.
func TestUnitGatesCompareAnExpressionsResult(t *testing.T) {
	prefix := reference("vpc", "TF_VAR_prefix", `value.split("-")[0]`)
	for _, tc := range []struct {
		name     string
		ref      stacksapi.Reference
		output   string
		secret   bool
		changed  []string
		digests  map[string]string
		finished bool
		skip     bool
	}{
		{"same result", prefix, `"vpc-2"`, false, []string{"vpc"}, map[string]string{"TF_VAR_prefix": digest("vpc")}, true, true},
		{"new result", prefix, `"net-2"`, false, []string{"vpc"}, map[string]string{"TF_VAR_prefix": digest("vpc")}, true, false},
		{"another output changed", prefix, `"vpc-2"`, false, []string{"other"}, map[string]string{"TF_VAR_prefix": digest("vpc")}, true, true},
		{"nothing changed", prefix, `"net-2"`, false, nil, nil, true, true},
		{"no digest", prefix, `"vpc-2"`, false, []string{"vpc"}, nil, true, false},
		{"never finished", prefix, `"vpc-2"`, false, []string{"vpc"}, nil, false, false},
		{"sensitive", prefix, `"vpc-2"`, true, []string{"vpc"}, map[string]string{"TF_VAR_prefix": ""}, true, false},
		{"missing", prefix, ``, false, []string{"vpc"}, nil, true, false},
		{"failing", reference("vpc", "TF_VAR_prefix", `fail("no")`), `"vpc-2"`, false, []string{"vpc"}, nil, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld("up", "down")
			w.exprs = referenceRegistry(t)
			w.depend("down", "up", false, tc.ref)
			if tc.output != "" {
				w.output("up", "vpc", tc.output, tc.secret)
			}
			run := lifecycle.Run{Account: w.acct, ID: kernel.NewULID(), Stack: w.stack("down").ID, CreatedAt: time.Now()}
			w.upstream[run.ID] = []Link{{Run: kernel.NewULID(), Stack: w.stack("up").ID, State: kernel.RunStateFinished, Changed: tc.changed}}
			if tc.finished {
				w.finished[run.Stack] = time.Unix(2, 0)
			}
			w.digests[run.Stack] = tc.digests
			gates, err := w.chain().Gates(t.Context(), w.acct, []lifecycle.Run{run})
			if err != nil {
				t.Fatal(err)
			}
			if got := gates[run.ID]; (got.Skip != "") != tc.skip || got.Waiting {
				t.Errorf("gate = %+v, want skip %t", got, tc.skip)
			}
		})
	}
}

// TestUnitGatesAnswerAFailingRead answers a failing read of the
// references' outputs or of the stack's last finished run.
func TestUnitGatesAnswerAFailingRead(t *testing.T) {
	w := newWorld("up", "down")
	w.exprs = referenceRegistry(t)
	w.depend("down", "up", false, reference("vpc", "V", "value"))
	run := lifecycle.Run{Account: w.acct, ID: kernel.NewULID(), Stack: w.stack("down").ID}
	w.upstream[run.ID] = []Link{{Stack: w.stack("up").ID, State: kernel.RunStateFinished, Changed: []string{"vpc"}}}
	w.finished[run.Stack] = time.Unix(2, 0)
	for _, fail := range []string{"outputs", "finished"} {
		w.fail = fail
		if _, err := w.chain().Gates(t.Context(), w.acct, []lifecycle.Run{run}); !errors.Is(err, errBroken) {
			t.Errorf("%s failing: %v", fail, err)
		}
	}
}

// TestUnitInputsHandARunItsReferencedOutputs resolves the references of a
// run's stack, records the digest of each value that is not sensitive,
// and leaves out a missing output when something other than references
// forced the run, failing it otherwise with the missing inputs named.
func TestUnitInputsHandARunItsReferencedOutputs(t *testing.T) {
	w := newWorld("up", "other", "down")
	w.exprs = referenceRegistry(t)
	w.depend("down", "up", false,
		reference("vpc", "TF_VAR_vpc", ""),
		reference("key", "KEY", ""),
		reference("vpc", "PREFIX", `value.split("-")[0]`),
		reference("absent", "TF_VAR_absent", ""),
	)
	w.output("up", "vpc", `"vpc-1"`, false)
	w.output("up", "key", `"s3cret"`, true)
	run := lifecycle.Run{
		Account: w.acct, ID: kernel.NewULID(), Stack: w.stack("down").ID, TriggeredBy: TriggerPrefix + "up",
	}
	w.upstream[run.ID] = []Link{{Stack: w.stack("up").ID, State: kernel.RunStateFinished}}
	_, err := w.chain().Inputs(t.Context(), run)
	if inv, ok := errors.AsType[*kernel.Invalid](err); !ok ||
		inv.Detail != "the following inputs are missing: up.absent => TF_VAR_absent" {
		t.Fatalf("a run only references triggered: %v", err)
	}
	if _, recorded := w.recorded[run.ID]; recorded {
		t.Error("a failed handover recorded its inputs")
	}
	for name, forced := range map[string]func() lifecycle.Run{
		"another trigger": func() lifecycle.Run { r := run; r.TriggeredBy = "alice"; return r },
		"another edge": func() lifecycle.Run {
			w.depend("down", "other", true)
			w.upstream[run.ID] = append(w.upstream[run.ID], Link{Stack: w.stack("other").ID})
			return run
		},
	} {
		r := forced()
		values, err := w.chain().Inputs(t.Context(), r)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got := map[string]string{}
		for _, v := range values {
			got[v.Reference.InputName] = v.Text
		}
		if !maps.Equal(got, map[string]string{"TF_VAR_vpc": "vpc-1", "KEY": "s3cret", "PREFIX": "vpc"}) {
			t.Errorf("%s: values = %v", name, got)
		}
		if want := map[string]string{"TF_VAR_vpc": digest("vpc-1"), "PREFIX": digest("vpc")}; !maps.Equal(w.recorded[r.ID], want) {
			t.Errorf("%s: recorded %v, want %v", name, w.recorded[r.ID], want)
		}
	}
}

// TestUnitInputsHandNothingWithoutReferences hands a run nothing when the
// chain has no resolver or its stack references nothing, and answers each
// port's failure.
func TestUnitInputsHandNothingWithoutReferences(t *testing.T) {
	w := newWorld("up", "down")
	run := lifecycle.Run{Account: w.acct, ID: kernel.NewULID(), Stack: w.stack("down").ID, TriggeredBy: TriggerPrefix + "up"}
	if values, err := w.chain().Inputs(t.Context(), run); values != nil || err != nil {
		t.Errorf("without a resolver: %v, %v", values, err)
	}
	w.exprs = referenceRegistry(t)
	w.depend("down", "up", false)
	if values, err := w.chain().Inputs(t.Context(), run); values != nil || err != nil {
		t.Errorf("without references: %v, %v", values, err)
	}
	w.edges = nil
	w.depend("down", "up", false, reference("vpc", "V", ""), reference("absent", "A", ""))
	w.output("up", "vpc", `"v"`, false)
	for _, fail := range []string{"dependsOn", "outputs", "upstreams", "record"} {
		w.fail = fail
		if _, err := w.chain().Inputs(t.Context(), run); !errors.Is(err, errBroken) {
			t.Errorf("%s failing: %v", fail, err)
		}
		if fail == "upstreams" {
			// Recording follows the missing input's decision.
			w.upstream[run.ID] = []Link{{Stack: w.stack("up").ID}}
			w.edges[0].TriggerAlways = true
		}
	}
	w.fail = ""
	w.output("up", "absent", `"a"`, false)
	w.edges[0].References = w.edges[0].References[:1]
	if values, err := w.chain().Inputs(t.Context(), run); err != nil || len(values) != 1 || !strings.EqualFold(values[0].Text, "v") {
		t.Errorf("Inputs = %v, %v", values, err)
	}
}
