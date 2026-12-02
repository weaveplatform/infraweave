package handover_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	configapi "github.com/weaveplatform/infraweave/internal/configuration/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/handover"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/references"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// inputs answers the values a run's references resolve to.
type inputs struct {
	values []references.Value
	err    error
	run    lifecycle.Run
}

func (i *inputs) Inputs(_ context.Context, run lifecycle.Run) ([]references.Value, error) {
	i.run = run
	return i.values, i.err
}

func value(input, text string, sensitive bool, kind string) references.Value {
	return references.Value{
		Reference: stacksapi.Reference{OutputName: "o", InputName: input, Type: kind},
		Text:      text, Sensitive: sensitive,
	}
}

// withInputs rebuilds w's service with in as its Inputs.
func withInputs(t *testing.T, w *world, in handover.Inputs) {
	t.Helper()
	w.svc = handover.New(handover.Deps{
		Store: w.store, Stacks: w.stacks, Spaces: w.spaces, Accounts: w.accounts,
		Environment: w.env, Tokens: w.tokens, Catalog: w.catalog, Objects: w.objects,
		Inputs: in,
	})
	w.svc.BindExpressions(registry(t))
	w.svc.BindSources(w.sources)
}

// TestUnitHandoverGivesARunItsReferencedOutputs hands a run each value
// its stack's references resolve to under its input name, a FILE_MOUNT
// reference's as an environment variable too, and a sensitive one by name
// alone with its value sealed; a stack variable or one of infraweave's own
// of the same name wins, and the values stay out of the run's recorded
// configuration.
func TestUnitHandoverGivesARunItsReferencedOutputs(t *testing.T) {
	w := newWorld(t)
	in := &inputs{values: []references.Value{
		value("TF_VAR_vpc", "vpc-1", false, stacksapi.ReferenceEnvironmentVariable),
		value("TF_VAR_key", "s3cret", true, stacksapi.ReferenceEnvironmentVariable),
		value("config.json", `{"a":1}`, false, stacksapi.ReferenceFileMount),
		value("REGION", "us", false, stacksapi.ReferenceEnvironmentVariable),
		value("TF_VAR_infraweave_stack_id", "upstream", false, stacksapi.ReferenceEnvironmentVariable),
	}}
	withInputs(t, w, in)
	w.env.resolved = configapi.Resolved{Elements: []configapi.Element{variable("REGION", "eu", false)}}
	h, err := w.firstHandover(t, w.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if in.run.ID != w.run.ID {
		t.Errorf("resolved the inputs of %s", in.run.ID)
	}
	env := map[string]workersapi.Variable{}
	for _, v := range h.Spec.Environment {
		if _, twice := env[v.Name]; twice {
			t.Errorf("%s is set twice", v.Name)
		}
		env[v.Name] = v
	}
	for name, want := range map[string]string{
		"TF_VAR_vpc": "vpc-1", "config.json": `{"a":1}`, "REGION": "eu", "TF_VAR_infraweave_stack_id": "infra",
	} {
		if v := env[name]; v.Value == nil || *v.Value != want {
			t.Errorf("%s = %+v, want %q", name, v, want)
		}
	}
	if v := env["TF_VAR_key"]; !v.WriteOnly || v.Value != nil {
		t.Errorf("a sensitive input is %+v", v)
	}
	var sec sealed
	if err := json.Unmarshal(h.Secrets.Reveal(), &sec); err != nil || sec.Environment["TF_VAR_key"] != "s3cret" {
		t.Errorf("sealed %+v, %v", sec.Environment, err)
	}
	if strings.Contains(fmt.Sprintf("%+v", h.Spec), "s3cret") {
		t.Error("the specification holds a sensitive input's value")
	}
	if doc, _ := json.Marshal(w.store.run.ResolvedConfig); bytes.Contains(doc, []byte("vpc-1")) || bytes.Contains(doc, []byte("TF_VAR_vpc")) {
		t.Errorf("the recorded configuration holds a referenced input: %s", doc)
	}
}

// TestUnitHandoverFailsOnAnInputItCannotResolve fails the handover with
// the chain's refusal, as a run missing a referenced output fails.
func TestUnitHandoverFailsOnAnInputItCannotResolve(t *testing.T) {
	w := newWorld(t)
	refusal := &kernel.Invalid{Detail: "the following inputs are missing: net.vpc => TF_VAR_vpc"}
	withInputs(t, w, &inputs{err: refusal})
	if _, err := w.firstHandover(t, w.run.ID); !errors.Is(err, refusal) {
		t.Errorf("a missing input: %v", err)
	}
}
