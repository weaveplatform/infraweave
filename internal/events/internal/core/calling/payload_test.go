package calling_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	eventsapi "github.com/weaveplatform/infraweave/internal/events/api"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

func (w *world) event(kind, document, input string) port.Message {
	m := w.message(pager)
	m.Event.Kind, m.Event.Document, m.Input, m.Event.Sequence = kind, json.RawMessage(document), json.RawMessage(input), 7
	return m
}

const (
	runID   = "01KRGN00000000000000000000"
	stackID = "01KSTACK000000000000000000"
)

func updated(extra string) string {
	return `{"state":"FINISHED","username":null,"note":null,"run":{"id":"` + runID + `","type":"TRACKED","state":"FINISHED",
		"commit":{"author":"Octo Cat","hash":"abc","message":"Fix it","url":"https://git.example.com/abc","created_at":1700000000000000000},
		"created_at":1700000001000000000,"updated_at":1700000002000000000,"triggered_by":"octo","flags":[]},
		"stack":{"id":"infra","ulid":"` + stackID + `","name":"Infra"}` + extra + `}`
}

const runInput = `{"account":{"name":"acme"},"run_updated":{"stack":{"labels":["prod"]}},"webhook_endpoints":[]}`

func (w *world) sent(m port.Message) string {
	w.t.Helper()
	if err := w.deliver(m); err != nil {
		w.t.Fatal(err)
	}
	return w.requests[len(w.requests)-1].body
}

func TestUnitDefaultPayloads(t *testing.T) {
	w := newWorld(t)
	w.stack = stacksapi.Stack{ID: kernel.NewULID(), Description: "The network"}
	login := "octocat"
	w.run = runsapi.CheckRun{Branch: "main", AuthorLogin: &login, Delta: &kernel.PlanDelta{Add: 1, Change: 2, Delete: 3, Resources: 9}}
	const head = `{"account":"acme","state":"FINISHED","stateVersion":7,"timestamp":1700000002,"run":{"id":"` + runID + `","branch":"main",` +
		`"commit":{"authorLogin":"octocat","authorName":"Octo Cat","hash":"abc","message":"Fix it","timestamp":1700000000,"url":"https://git.example.com/abc"},"createdAt":1700000001,`
	want := head + `"delta":{"added":1,"changed":2,"deleted":3,"resources":9},"triggeredBy":"octo","type":"TRACKED"},` +
		`"stack":{"id":"infra","name":"Infra","description":"The network","labels":["prod"]}}`
	if got := w.sent(w.event(runsapi.UpdatedKind, updated(""), runInput)); got != want {
		t.Errorf("a run's payload is\n%s\nwant\n%s", got, want)
	}
	w.module = registryapi.Module{ID: kernel.NewULID(), Description: "A module"}
	if got := w.sent(w.event(runsapi.UpdatedKind, updated(`,"is_module":true`), runInput)); !strings.Contains(got, `"description":"A module"`) {
		t.Errorf("a module's run has the payload %s", got)
	}
	w.noRun, w.stack, w.module = true, stacksapi.Stack{}, registryapi.Module{}
	got := w.sent(w.event(runsapi.UpdatedKind, updated(""), runInput))
	if !strings.Contains(got, `"delta":null`) || !strings.Contains(got, `"authorLogin":null`) || !strings.Contains(got, `"description":""`) {
		t.Errorf("a run that is gone has the payload %s", got)
	}

	version := `{"module":{"administrative":false,"branch":"main","id":"terraform-aws-vpc","labels":[],"name":"vpc","namespace":"acme","project_root":"",
		"repository":"vpc","space":{"id":"legacy","labels":[],"name":"legacy"},"terraform_provider":"aws","worker_pool":null},
		"version":{"commit":{"author":"o","branch":"main","created_at":1,"hash":"a","message":"m","tag":"","url":""},"created_at":1,"id":"01KVERSION0000000000000000","latest":true,"number":"1.2.0","state":"ACTIVE","test_runs":[]}}`
	want = `{"account":"acme","timestamp":1777863721,"module":{"id":"terraform-aws-vpc","name":"vpc","terraformProvider":"aws","space":"legacy"},` +
		`"version":{"id":"01KVERSION0000000000000000","number":"1.2.0","state":"ACTIVE","yanked":false}}`
	if got := w.sent(w.event(registryapi.VersionUpdatedKind, version, `{}`)); got != want {
		t.Errorf("a module version's payload is\n%s\nwant\n%s", got, want)
	}

	if got := w.sent(w.event(eventsapi.WorkerUsageKind, `{"severity":"WARNING"}`, `{}`)); got != `{"severity":"WARNING"}` {
		t.Errorf("a worker usage's payload is %s", got)
	}
}

func TestUnitAPayloadThatCantBeBuiltIsNotSent(t *testing.T) {
	stack := stacksapi.Stack{ID: kernel.NewULID()}
	module := registryapi.Module{ID: kernel.NewULID()}
	for name, c := range map[string]struct{ kind, document, input, fail string }{
		"run":            {runsapi.UpdatedKind, updated(""), runInput, "run"},
		"stack":          {runsapi.UpdatedKind, updated(""), runInput, "stack"},
		"module":         {runsapi.UpdatedKind, updated(`,"is_module":true`), runInput, "module"},
		"account":        {runsapi.UpdatedKind, updated(""), runInput, "account"},
		"error account":  {"internal_error", `{}`, `{}`, "account"},
		"version":        {registryapi.VersionUpdatedKind, `{}`, `{}`, "account"},
		"run document":   {runsapi.UpdatedKind, `[]`, runInput, ""},
		"run input":      {runsapi.UpdatedKind, updated(""), `[]`, ""},
		"error input":    {"internal_error", `{}`, `[]`, ""},
		"version's":      {registryapi.VersionUpdatedKind, `[]`, `{}`, ""},
		"an unknown one": {"space.deleted", `{}`, `{}`, ""},
	} {
		w := newWorld(t)
		w.stack, w.module, w.fail = stack, module, c.fail
		err := w.deliver(w.event(c.kind, c.document, c.input))
		if err == nil || c.fail != "" && !errors.Is(err, errStop) || len(w.requests) != 0 {
			t.Errorf("%s: %v, %d requests", name, err, len(w.requests))
		}
	}
}

func TestUnitARunsPayloadOutsideADeliveryHasTheLabelsOfNow(t *testing.T) {
	w := newWorld(t)
	w.stack = stacksapi.Stack{ID: kernel.NewULID(), Description: "The network"}
	m := w.event(runsapi.UpdatedKind, updated(""), runInput)
	got, err := w.sink().RunPayload(t.Context(), m.Event)
	if err != nil {
		t.Fatal(err)
	}
	if want := w.sent(m); strings.Replace(string(got), `"current"`, `"prod"`, 1) != want {
		t.Errorf("the payload is\n%s\nwant\n%s", got, want)
	}
	w.module = registryapi.Module{ID: kernel.NewULID(), Labels: []string{"vpc"}}
	module := w.event(runsapi.UpdatedKind, updated(`,"is_module":true`), runInput).Event
	if got, err = w.sink().RunPayload(t.Context(), module); err != nil || !strings.Contains(string(got), `"labels":["vpc"]`) {
		t.Errorf("a module's run has the payload %s, %v", got, err)
	}
	for _, step := range []string{"account", "labels", "run"} {
		w.fail = step
		if _, err := w.sink().RunPayload(t.Context(), m.Event); !errors.Is(err, errStop) {
			t.Errorf("without the %s: %v", step, err)
		}
	}
	w.fail = "module"
	if _, err := w.sink().RunPayload(t.Context(), module); !errors.Is(err, errStop) {
		t.Errorf("without the module: %v", err)
	}
	m.Event.Document = json.RawMessage(`[]`)
	if _, err := w.sink().RunPayload(t.Context(), m.Event); err == nil {
		t.Error("a document that is no run has a payload")
	}
}
