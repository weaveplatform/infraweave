package read_test

import (
	"slices"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/runtimeconfig"
)

func TestUnitTraceStatus(t *testing.T) {
	waited := []lifecycle.Step{{State: kernel.RunStateQueued}, {State: kernel.RunStateReady}}
	worked := slices.Concat(waited, []lifecycle.Step{{State: kernel.RunStatePreparing}})
	for name, c := range map[string]struct {
		state   kernel.RunState
		history []lifecycle.Step
		stored  bool
		want    read.TraceStatus
	}{
		"waiting for a worker":       {kernel.RunStateReady, waited, false, read.TracesProcessing},
		"on a worker":                {kernel.RunStatePlanning, worked, false, read.TracesPartial},
		"waiting for confirmation":   {kernel.RunStateUnconfirmed, worked, true, read.TracesPartial},
		"canceled before any worker": {kernel.RunStateCanceled, waited, false, read.TracesNotEligible},
		"ended with its spans":       {kernel.RunStateFinished, worked, true, read.TracesAvailable},
		"ended without spans":        {kernel.RunStateFailed, worked, false, read.TracesUnavailable},
	} {
		if got := read.TraceStatusOf(lifecycle.Run{State: c.state}, c.history, c.stored); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}

func usingTool(name, version string) *runtimeconfig.Record {
	return &runtimeconfig.Record{
		Execution:     runtimeconfig.Execution{Tool: &runtimeconfig.Tool{Name: name}},
		Configuration: runtimeconfig.Configuration{TerraformVersion: version},
	}
}

// TestUnitMetricsStatus says why a run has no worker metrics: its tool
// records nothing, it isn't measured yet, or its spans never came.
func TestUnitMetricsStatus(t *testing.T) {
	t.Parallel()
	waited := []lifecycle.Step{{State: kernel.RunStateQueued}}
	worked := []lifecycle.Step{{State: kernel.RunStateQueued}, {State: kernel.RunStatePreparing}}
	tofu, now := usingTool("tofu", "1.11.0"), time.Unix(1_800_000_000, 0)
	terragrunt := usingTool("tofu", "1.11.0")
	terragrunt.Configuration.Terragrunt = &runtimeconfig.Terragrunt{}
	const finished, planning = kernel.RunStateFinished, kernel.RunStatePlanning
	for name, c := range map[string]struct {
		state     kernel.RunState
		config    *runtimeconfig.Record
		history   []lifecycle.Step
		diagnosis *read.Diagnosis
		ago       time.Duration
		want      read.TraceStatus
	}{
		"waiting for a worker":       {state: kernel.RunStateReady, history: waited, want: read.TracesProcessing},
		"on a worker":                {state: planning, config: tofu, history: worked, want: read.TracesProcessing},
		"canceled before any worker": {state: kernel.RunStateCanceled, history: waited, want: read.TracesNotEligible},
		"Terraform":                  {state: planning, config: usingTool("terraform", "1.13.0"), history: worked, want: read.MetricsNotEligibleTerraform},
		"an early OpenTofu":          {state: finished, config: usingTool("tofu", "1.9.0"), history: worked, want: read.TracesNotEligible},
		"Terragrunt":                 {state: finished, config: terragrunt, history: worked, want: read.TracesNotEligible},
		"no tool of its own":         {state: finished, config: &runtimeconfig.Record{}, history: worked, want: read.TracesNotEligible},
		"just ended":                 {state: finished, config: tofu, history: worked, want: read.TracesProcessing},
		"measured":                   {state: finished, config: tofu, history: worked, diagnosis: &read.Diagnosis{Measured: true}, want: read.TracesAvailable},
		"measured without spans":     {state: finished, config: tofu, history: worked, diagnosis: &read.Diagnosis{}, want: read.TracesUnavailable},
		"never measured":             {state: finished, config: tofu, history: worked, ago: 2 * time.Hour, want: read.TracesUnavailable},
	} {
		run := lifecycle.Run{State: c.state, ResolvedConfig: c.config, StateChangedAt: now.Add(-c.ago)}
		if got := read.MetricsStatusOf(run, c.history, c.diagnosis, now); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}

// TestUnitRunOutcome says in words how a run ended, with its last note.
func TestUnitRunOutcome(t *testing.T) {
	t.Parallel()
	note := "exit status 1"
	after := func(states ...kernel.RunState) []lifecycle.Step {
		out := make([]lifecycle.Step, len(states))
		for i, s := range states {
			out[i].State = s
		}
		out[len(out)-1].Note = &note
		return out
	}
	for want, c := range map[string]struct {
		run     lifecycle.Run
		history []lifecycle.Step
	}{
		"Finished":               {lifecycle.Run{State: kernel.RunStateFinished}, after(kernel.RunStateApplying, kernel.RunStateFinished)},
		"Failed during planning": {lifecycle.Run{State: kernel.RunStateFailed}, after(kernel.RunStatePlanning, kernel.RunStateFailed)},
		"Failed during applying": {lifecycle.Run{State: kernel.RunStateFailed, FailedIn: kernel.RunStateApplying}, after(kernel.RunStateDestroying, kernel.RunStateFailed)},
		"Failed":                 {lifecycle.Run{State: kernel.RunStateFailed}, after(kernel.RunStateReady, kernel.RunStateFailed)},
	} {
		if title, got := (read.View{Run: c.run, History: c.history}).Outcome(); title != want || got == nil || *got != note {
			t.Errorf("Outcome = %q with the note %v, want %q", title, got, want)
		}
	}
}
