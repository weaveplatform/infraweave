package lifecycle_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/machine"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/runtimeconfig"
)

var errQueue = errors.New("the queue is down")

// keptJobs keeps the kind of each job it takes, and fails those of fail.
type keptJobs struct {
	kinds []string
	fail  string
}

func (j *keptJobs) EnqueueTx(_ context.Context, k queue.Kind, _ any, _ ...queue.Option) (int64, error) {
	if k.Name == j.fail {
		return 0, errQueue
	}
	j.kinds = append(j.kinds, k.Name)
	return 1, nil
}

func usingTool(name, version string) *runtimeconfig.Record {
	return &runtimeconfig.Record{
		Execution:     runtimeconfig.Execution{Tool: &runtimeconfig.Tool{Name: name}},
		Configuration: runtimeconfig.Configuration{TerraformVersion: version},
	}
}

// TestUnitEndedRunsAreMeasured takes every edge of the machine and checks
// that a run is measured once it ends, and only when its tool records spans,
// and that its trace is exported if a worker was ever handed it.
func TestUnitEndedRunsAreMeasured(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		config  *runtimeconfig.Record
		records bool
	}{
		"OpenTofu that records":   {usingTool("tofu", "1.10.0"), true},
		"OpenTofu before it did":  {usingTool("tofu", "1.9.9"), false},
		"Terraform":               {usingTool("terraform", "1.13.0"), false},
		"no worker ever took one": {nil, false},
	} {
		for _, e := range machine.Edges() {
			if e.From == machine.Created || !slices.Contains(e.Types, kernel.RunTypeTracked) {
				continue
			}
			jobs := &keptJobs{}
			if err := moveWith(t, c.config, e, jobs); err != nil {
				t.Fatalf("%s, %s: %v", name, e.ID, err)
			}
			if got, want := slices.Contains(jobs.kinds, lifecycle.MeasureKind.Name), c.records && e.To.Terminal(); got != want {
				t.Errorf("%s, %s: measured %v, want %v", name, e.ID, got, want)
			}
			if got, want := slices.Contains(jobs.kinds, lifecycle.ExportTraceKind.Name), c.config != nil && e.To.Terminal(); got != want {
				t.Errorf("%s, %s: exported %v, want %v", name, e.ID, got, want)
			}
			for _, kind := range jobs.kinds {
				if moveWith(t, c.config, e, &keptJobs{fail: kind}) == nil {
					t.Errorf("%s: a %s that can't be queued let the run move", e.ID, kind)
				}
			}
		}
	}
}

func moveWith(t *testing.T, config *runtimeconfig.Record, e machine.Edge, jobs lifecycle.Jobs) error {
	t.Helper()
	s := &oneRun{run: lifecycle.Run{
		Account: kernel.NewAccountID(), Stack: kernel.NewULID(), ID: kernel.NewULID(),
		Type: kernel.RunTypeTracked, State: e.From, Version: 1, ResolvedConfig: config,
	}}
	l := lifecycle.New(lifecycle.Deps{Store: s, Stacks: anyStack{}, Events: anyEvent{}, Jobs: jobs})
	l.BindModules(&moduleEnds{})
	//nolint:wrapcheck // the error under test
	return tx.Do(t.Context(), anyDB{}, tx.Options{}, func(ctx context.Context) error {
		_, err := l.Transition(ctx, lifecycle.Request{
			Account: s.run.Account, Run: s.run.ID, Version: 1, To: e.To, Driver: e.Drivers[0], Checked: e.Guards,
		})
		return err
	})
}
