package inputbuilder

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/policies/core/inputs"
)

func approvalInputFacts() policyapi.RunInputFacts {
	facts := inputFacts()
	facts.Type = policyapi.Approval
	return facts
}

// chainLevels reads the run IDs and stack slugs of trigger, outermost
// first, and whether the innermost level's trigger is null.
func chainLevels(trigger inputs.Field[*inputs.RunTrigger]) ([][2]string, bool) {
	var out [][2]string
	for {
		t, ok := trigger.Get()
		if !ok {
			return out, trigger.IsNull()
		}
		run, _ := t.Run.Get()
		stack, _ := t.Stack.Get()
		id, _ := run.ID.Get()
		slug, _ := stack.ID.Get()
		out = append(out, [2]string{id, slug})
		trigger = t.Trigger
	}
}

// TestUnitRunInputCarriesTheTriggerChain nests a run's trigger chain in
// the plan, approval and trigger inputs, its direct upstream outermost,
// answers a known empty chain as null and an unknown one as absent, and
// refuses a chain past MaxTriggerDepth or a level without its run.
func TestUnitRunInputCarriesTheTriggerChain(t *testing.T) {
	parent, grand := kernel.NewULID(), kernel.NewULID()
	chain := known([]policyapi.TriggerFacts{{Run: parent, Stack: "app"}, {Run: grand, Stack: "network"}})
	want := [][2]string{{parent.String(), "app"}, {grand.String(), "network"}}
	read := func(t *testing.T, facts policyapi.RunInputFacts) inputs.Field[*inputs.RunTrigger] {
		t.Helper()
		raw, err := (Builder{}).BuildRunInput(t.Context(), facts)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Run        map[string]json.RawMessage `json:"run"`
			Infraweave *struct {
				Run map[string]json.RawMessage `json:"run"`
			} `json:"infraweave"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		r := doc.Run
		if doc.Infraweave != nil {
			r = doc.Infraweave.Run
		}
		var out inputs.Field[*inputs.RunTrigger]
		if trigger, ok := r["trigger"]; ok {
			if err := json.Unmarshal(trigger, &out); err != nil {
				t.Fatal(err)
			}
		}
		return out
	}
	for name, facts := range map[string]func() policyapi.RunInputFacts{
		"trigger":  terminalInputFacts,
		"plan":     inputFacts,
		"approval": approvalInputFacts,
	} {
		t.Run(name, func(t *testing.T) {
			f := facts()
			f.Run.Trigger = chain
			if got, null := chainLevels(read(t, f)); len(got) != 2 || got[0] != want[0] || got[1] != want[1] || !null {
				t.Errorf("the chain = %v, innermost null %v", got, null)
			}
			f.Run.Trigger = policyapi.Fact[[]policyapi.TriggerFacts]{Known: true}
			if got := read(t, f); !got.IsNull() {
				t.Errorf("a run no dependency caused has trigger %+v", got)
			}
		})
	}
	if got := read(t, inputFacts()); got.Present() {
		t.Errorf("an unknown chain is present: %+v", got)
	}
	long := make([]policyapi.TriggerFacts, policyapi.MaxTriggerDepth+1)
	for i := range long {
		long[i] = policyapi.TriggerFacts{Run: kernel.NewULID(), Stack: "s"}
	}
	for name, trigger := range map[string]policyapi.Fact[[]policyapi.TriggerFacts]{
		"too deep":           known(long),
		"no run":             known([]policyapi.TriggerFacts{{Stack: "app"}}),
		"unknown with value": {Value: &long},
	} {
		f := inputFacts()
		f.Run.Trigger = trigger
		if _, err := (Builder{}).BuildRunInput(t.Context(), f); !errors.Is(err, policyapi.ErrInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
