package read

import (
	"context"
	"fmt"
	"time"

	"github.com/weaveplatform/infraweave/internal/iac"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// Place is where a run stands among its stack's: for a tracked run, the
// tracked runs on its branch created right before and right after it, nil
// at either end and for a run of another type, and whether it is the run that last changed its
// stack's state.
type Place struct {
	Previous, Next *kernel.ULID
	MostRecent     bool
}

// Objects tells which of up to 500 keys of a store hold an object that has
// not expired by at; blobs.Objects is one.
type Objects interface {
	AvailableBatch(ctx context.Context, store objectstore.Name, keys []string, at time.Time) (map[string]bool, error)
}

// Expired reports whether r waits for confirmation without the plan it
// would apply: the workspace its worker saved with the plan has expired.
func (s *Service) Expired(ctx context.Context, r lifecycle.Run) (bool, error) {
	out, err := s.expired(ctx, r.Account, []lifecycle.Run{r})
	return out[r.ID], err
}

// expired are those of acct's runs that wait for confirmation and whose
// saved workspace, which holds the plan, has expired. A run that recorded
// no workspace has none to lose.
func (s *Service) expired(ctx context.Context, acct kernel.AccountID, runs []lifecycle.Run) (map[kernel.ULID]bool, error) {
	out := map[kernel.ULID]bool{}
	var waiting []kernel.ULID
	for _, r := range runs {
		if r.State == kernel.RunStateUnconfirmed {
			waiting = append(waiting, r.ID)
		}
	}
	if len(waiting) == 0 || s.d.Objects == nil {
		return out, nil
	}
	saved, err := s.d.Store.Workspaces(ctx, acct, waiting)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	if len(saved) == 0 {
		return out, nil
	}
	keys := make([]string, 0, len(saved))
	for _, k := range saved {
		keys = append(keys, k)
	}
	kept, err := s.d.Objects.AvailableBatch(ctx, objectstore.Workspaces, keys, s.now())
	if err != nil {
		return nil, fmt.Errorf("runs: read whether the saved plans expired: %w", err)
	}
	for run, k := range saved {
		out[run] = !kept[k]
	}
	return out, nil
}

// now is the time by the service's clock.
func (s *Service) now() time.Time {
	if s.d.Now == nil {
		return time.Now()
	}
	return s.d.Now()
}

// DeletesStack reports whether r's finish deletes its stack st: the
// destroy run st's deletion created, or one it found unended, since a
// stack being deleted goes with the first destroy run that finishes.
//
// ref: decision 0008 § "Destroy on delete"
func DeletesStack(r lifecycle.Run, st stacksapi.Settings) bool {
	return r.DeletesStack || r.Type == kernel.RunTypeDestroy && !r.State.Terminal() && st.Deleting
}

// DetailedResources reports whether the resource changes of r, a run of
// the stack st, can be read one by one, as the changes package reads them:
// those of a Terraform or OpenTofu stack.
func DetailedResources(r lifecycle.Run, st stacksapi.Settings) bool {
	k := iac.Kind(st.Vendor)
	return r.Module == nil && (k == iac.Terraform || k == iac.OpenTofu)
}
