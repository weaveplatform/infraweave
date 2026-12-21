package http

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
)

// moduleRunViews is runsapi.ModuleRunViews over the read service,
// rendering each run as runOf serves a stack's.
type moduleRunViews struct{ r *read.Service }

// NewModuleRunViews returns the module run views read through r.
func NewModuleRunViews(r *read.Service) runsapi.ModuleRunViews { return moduleRunViews{r: r} }

// Views implements runsapi.ModuleRunViews.
func (m moduleRunViews) Views(ctx context.Context, p kernel.Principal, module kernel.ULID, runs []kernel.ULID) ([]json.RawMessage, error) {
	views, err := m.r.ModuleRuns(ctx, p, module, runs)
	if err != nil {
		return nil, err //nolint:wrapcheck // the read service names the read
	}
	out := make([]json.RawMessage, len(views))
	for i, v := range views {
		if out[i], err = json.Marshal(runOf(v)); err != nil {
			return nil, fmt.Errorf("runs: encode the view of run %s: %w", v.Run.ID, err)
		}
	}
	return out, nil
}
