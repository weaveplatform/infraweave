package http

import (
	"errors"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/control"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/trigger"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

func TestUnitAnActionIsRefusedInTheOperationsWords(t *testing.T) {
	for what, c := range map[string]struct {
		err  error
		want string
		keep bool
	}{
		"decided already": {err: &control.Refused{State: kernel.RunStateConfirmed, Needs: "a confirm needs a run that waits"}, want: "The run is CONFIRMED; a confirm needs a run that waits."},
		"not approved":    {err: &control.Refused{State: kernel.RunStateUnconfirmed, Needs: read.ConfirmNeedsApproval}, want: "The run is UNCONFIRMED; " + read.ConfirmNeedsApproval + ".", keep: true},
		"disabled":        {err: lifecycle.ErrDisabled, want: "The stack is disabled; enable it to trigger runs."},
		"no commit":       {err: trigger.ErrNoCommit, want: "The stack tracks no commit yet; name one with commitSha or sync the stack."},
		"no stack":        {err: stacksapi.ErrNotFound, want: `No stack "infra" in this account.`},
		"another's run":   {err: read.ErrNotFound, want: `No run "r" in this account.`},
	} {
		got, ok := errors.AsType[*runsapi.ActionRefused](refusal(c.err, "infra", "r"))
		if !ok || got.Detail != c.want || got.Keep != c.keep {
			t.Errorf("%s: %+v", what, got)
		}
	}
	failed := errors.New("the database is down")
	if err := refusal(failed, "infra", "r"); !errors.Is(err, failed) {
		t.Errorf("a failure = %v", err)
	}
	if err := refusal(nil, "infra", "r"); err != nil {
		t.Errorf("no error = %v", err)
	}
}
