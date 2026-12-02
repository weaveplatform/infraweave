package http

import (
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/dependencies"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// TestUnitRunAnswersItsChain answers the runs a run waits for, those
// that wait for it and those it triggered, each with its stack, and the
// chain's workflow.
func TestUnitRunAnswersItsChain(t *testing.T) {
	first := kernel.NewULID()
	at := time.Unix(1_800_000_000, 0)
	up := read.Linked{
		Link:  dependencies.Link{ID: kernel.NewULID(), Run: first, State: kernel.RunStateFinished, UpdatedAt: at},
		Stack: stacksapi.Stack{Slug: "network", Name: "Network"},
	}
	down := read.Linked{
		Link:  dependencies.Link{ID: kernel.NewULID(), Run: kernel.NewULID(), State: kernel.RunStateQueued, UpdatedAt: at},
		Stack: stacksapi.Stack{Slug: "edge", Name: "Edge"},
	}
	v := read.View{
		Run:   lifecycle.Run{ID: kernel.NewULID(), Workflow: &first},
		Chain: read.Chain{DependsOn: []read.Linked{up}, DependedOnBy: []read.Linked{down}, Triggered: []read.Linked{down}},
	}
	r := runOf(v)
	want := api.RunDependency{
		Id: up.ID.String(), RunId: first.String(), State: api.RunStateFINISHED,
		StackId: "network", StackName: "Network", RunUpdatedAt: 1_800_000_000,
	}
	if len(r.DependsOn) != 1 || r.DependsOn[0] != want || len(r.IsDependedOnBy) != 1 ||
		r.IsDependedOnBy[0].StackId != "edge" || len(r.TriggeredRuns) != 1 || r.WorkflowId != first.String() {
		t.Errorf("the run's chain = %+v %+v %+v %s", r.DependsOn, r.IsDependedOnBy, r.TriggeredRuns, r.WorkflowId)
	}
}
