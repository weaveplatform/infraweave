package pg_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/control"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/review"
)

func TestAccSupersedeRefusesInvalidInputAndMissingOwners(t *testing.T) {
	w := newWorld(t)
	service := control.New(control.Deps{DB: w.db, Store: w.store, Stacks: w.stacks, Spaces: &creationSpaces{account: w.acct}, Lifecycle: w.lc})
	if _, err := service.Supersede(t.Context(), w.acct, w.stack, "feature", "new"); !errors.Is(err, runsapi.ErrNoTransaction) {
		t.Errorf("outside a transaction: %v", err)
	}
	for _, reason := range []string{"account", "stack", "branch", "commit", "missing owner", "stack read", "space hold", "stack lock", "run read"} {
		t.Run(reason, func(t *testing.T) {
			w := newWorld(t)
			account, stack, branch, hash := w.acct, w.stack, "feature", "new"
			spaces := &creationSpaces{account: w.acct}
			cause := errors.New("owner port unavailable")
			deps := control.Deps{DB: w.db, Store: w.store, Stacks: heldCreationStacks{w.stacks}, Spaces: spaces, Lifecycle: w.lc}
			want := runsapi.ErrSupersedeInput
			switch reason {
			case "account":
				account = kernel.AccountID{}
			case "stack":
				stack = kernel.ULID{}
			case "branch":
				branch = ""
			case "commit":
				hash = ""
			case "missing owner":
				deps.Spaces, want = nil, kernel.ErrUnavailable
			case "stack read":
				w.stacks.err["Settings"], want = cause, cause
			case "space hold":
				spaces.err, want = cause, cause
			case "stack lock":
				w.stacks.err["LockForRun"], want = cause, cause
			case "run read":
				deps.Store, want = failingProposals{w.store, cause}, cause
			}
			err := w.in(t, func(ctx context.Context) error {
				_, err := control.New(deps).Supersede(ctx, account, stack, branch, hash)
				return err
			})
			if !errors.Is(err, want) {
				t.Errorf("superseding: %v, want %v", err, want)
			}
		})
	}
}

// failingProposals is a store whose read of a branch's proposals fails.
type failingProposals struct {
	control.Store
	cause error
}

func (f failingProposals) PlanningProposed(context.Context, kernel.AccountID, kernel.ULID, string, string) ([]lifecycle.Run, error) {
	return nil, f.cause
}

func TestUnitReviewRefusesInvalidInput(t *testing.T) {
	t.Parallel()
	for pointer, in := range map[string]struct {
		decision review.Decision
		note     string
	}{
		"/decision": {"MAYBE", ""},
		"/note":     {review.Approve, strings.Repeat("é", control.MaxComment+1)},
	} {
		_, err := control.New(control.Deps{}).Review(t.Context(), kernel.Principal{}, "network", "", in.decision, &in.note, nil)
		var invalid *kernel.Invalid
		if !errors.As(err, &invalid) || invalid.Errors[0].Pointer != pointer {
			t.Errorf("%s: %v", pointer, err)
		}
	}
}
