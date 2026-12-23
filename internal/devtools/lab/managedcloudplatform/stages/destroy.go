package stages

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
)

// The states a teardown records for a stage. NeverApplied and Empty
// destroy nothing; Destroyed ran Terraform's destroy; Kept is a stage the
// teardown did not destroy whose state still holds resources.
const (
	NeverApplied = "never-applied"
	Empty        = "empty"
	Destroyed    = "destroyed"
	Kept         = "kept"
)

// Destroy is what Engine.Destroy is given.
type Destroy struct {
	// Bound bounds Before and Terraform's destroy together: the destroy
	// has what Before left of it.
	Bound time.Duration
	// Pending reports that the journal records the stage as pending: an
	// empty state of such a stage was never applied.
	Pending bool
	// Before, when set, runs once the state is known to hold resources and
	// before anything is destroyed, with a context that ends with Bound;
	// its error stops the destroy.
	Before func(ctx context.Context) error
}

// unapplied reports whether ts is a local stage without a state file,
// which Terraform never applied: there is nothing to initialize or list.
func unapplied(ts *terraform.Stage) bool {
	if ts.Backend != nil {
		return false
	}
	_, err := os.Stat(filepath.Join(ts.Directory, terraform.StateFile))
	return errors.Is(err, os.ErrNotExist)
}

// open renews every provider's credentials and initializes st's stage on
// its backend, from st's directory, which a fresh process rebuilt from
// the store holds without Terraform's data directory. A local stage
// without a state file is returned uninitialized, with never set.
func (e *Engine) open(ctx context.Context, st Stage) (ts *terraform.Stage, never bool, err error) {
	ts, err = e.stage(st)
	if err != nil {
		return nil, false, err
	}
	if unapplied(ts) {
		return ts, true, nil
	}
	if err := e.refresh(ctx); err != nil {
		return nil, false, err
	}
	if err := ts.Init(ctx); err != nil {
		return nil, false, err //nolint:wrapcheck // Init's Failure names the stage
	}
	return ts, false, nil
}

// Check refuses st before anything of the run is destroyed when its state
// holds resources that are not the journal owner's: terraform.ErrOwner
// for a state or variables file naming another owner. A stage never
// applied, or whose state is empty, passes.
func (e *Engine) Check(ctx context.Context, st Stage) error {
	ts, never, err := e.open(ctx, st)
	if err != nil {
		return fmt.Errorf("%s: %w", e.name(st), err)
	}
	if never {
		return nil
	}
	listed, err := ts.StateList(ctx)
	if err != nil {
		return fmt.Errorf("%s: %w", e.name(st), err)
	}
	if len(listed) == 0 {
		return nil
	}
	if err := ts.VerifyStateOwner(ctx, e.Journal.Owner()); err != nil {
		return fmt.Errorf("%s: %w", e.name(st), err)
	}
	return nil
}

// StateList lists the addresses in st's state on its backend: none for a
// local stage without a state file, which was never applied.
func (e *Engine) StateList(ctx context.Context, st Stage) ([]string, error) {
	ts, never, err := e.open(ctx, st)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", e.name(st), err)
	}
	if never {
		return nil, nil
	}
	listed, err := ts.StateList(ctx)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", e.name(st), err)
	}
	return listed, nil
}

// Destroy destroys st within d.Bound and reads its state back. A local
// stage without a state file, and a pending stage whose state is empty,
// were never applied; any other empty state is empty; neither runs
// Terraform's destroy. Otherwise d.Before runs, then terraform.Stage's
// Destroy, which refuses a state or variables file of another owner, and
// on the local backend the state after it is saved to the store, so a
// later cleanup from another process reads what remains. A destroy
// terraform.Retryable says a later attempt can pass runs again within the
// same bound.
func (e *Engine) Destroy(ctx context.Context, st Stage, d Destroy) (terraform.Destroyed, error) {
	name := e.name(st)
	ts, never, err := e.open(ctx, st)
	if err != nil {
		return terraform.Destroyed{}, fmt.Errorf("%s: %w", name, err)
	}
	if never {
		return terraform.Destroyed{State: NeverApplied, EmptyState: true}, nil
	}
	listed, err := ts.StateList(ctx)
	if err != nil {
		return terraform.Destroyed{}, fmt.Errorf("%s: %w", name, err)
	}
	if len(listed) == 0 {
		state := Empty
		if d.Pending {
			state = NeverApplied
		}
		return terraform.Destroyed{State: state, EmptyState: true}, nil
	}
	bound := d.Bound
	if d.Before != nil {
		started := time.Now()
		bctx, cancel := context.WithTimeout(ctx, d.Bound)
		err := d.Before(bctx)
		cancel()
		if err != nil {
			return terraform.Destroyed{}, fmt.Errorf("%s: %w", name, err)
		}
		if bound -= time.Since(started); bound <= 0 {
			return terraform.Destroyed{}, fmt.Errorf("%s: %w: Before spent the destroy's bound", name, context.DeadlineExceeded)
		}
	}
	var destroyed terraform.Destroyed
	again := false
	err = e.retry(ctx, st, bound, func(left time.Duration) error {
		if again {
			if err := e.refresh(ctx); err != nil {
				return err
			}
		}
		again = true
		var err error
		destroyed, err = ts.Destroy(ctx, e.Journal.Owner(), left)
		if serr := e.saveState(ctx, st.Key(e.Journal.Owner()), ts); serr != nil {
			return unsaved(errors.Join(err, serr), serr)
		}
		return err //nolint:wrapcheck // Destroy's failure names the stage
	})
	if err != nil {
		return destroyed, fmt.Errorf("%s: %w", name, err)
	}
	return destroyed, nil
}
