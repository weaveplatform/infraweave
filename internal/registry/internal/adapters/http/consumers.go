package http

import (
	"context"
	"encoding/json"
	"fmt"
	"math"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/consumer"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// WithConsumers returns s reading what stacks use and consume through c.
func (s Server) WithConsumers(c *consumer.Service) Server { s.consumers = c; return s }

// StackVersions renders the module versions stacks use as the API serves
// a version, for the stack view.
type StackVersions struct{ s Server }

var _ stacksapi.ModuleVersionsUsed = StackVersions{}

// StackVersions is s's rendering of the versions stacks use.
func (s Server) StackVersions() StackVersions { return StackVersions{s} }

// ModuleVersionsUsed renders the versions each of p's account's stacks
// uses, each version once however many of the stacks use it.
func (r StackVersions) ModuleVersionsUsed(ctx context.Context, p kernel.Principal, stacks []kernel.ULID) (map[kernel.ULID][]stacksapi.ModuleVersion, error) {
	used, err := r.s.consumers.Used(ctx, p, stacks)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	views := map[kernel.ULID]json.RawMessage{}
	out := make(map[kernel.ULID][]stacksapi.ModuleVersion, len(used))
	for stack, us := range used {
		for _, u := range us {
			if _, known := views[u.Version.ID]; !known {
				view, err := r.s.versionView(ctx, p, u.Module, u.Version)
				if err != nil {
					return nil, err
				}
				if views[u.Version.ID], err = json.Marshal(view); err != nil {
					return nil, fmt.Errorf("registry: encode version %s: %w", u.Version.ID, err)
				}
			}
			out[stack] = append(out[stack], stacksapi.ModuleVersion{View: views[u.Version.ID]})
		}
	}
	return out, nil
}

// consumersView is the stacks of p's account that consume v and that p
// reads, and how many stacks of any account consume it.
func (s Server) consumersView(ctx context.Context, p kernel.Principal, v version.Version) ([]api.StackRef, int32, error) {
	if s.consumers == nil {
		return []api.StackRef{}, 0, nil
	}
	stacks, all, err := s.consumers.Consumers(ctx, p, v)
	if err != nil {
		return nil, 0, err //nolint:wrapcheck // the store names the read
	}
	out := make([]api.StackRef, len(stacks))
	for i, st := range stacks {
		out[i] = api.StackRef{Id: st.Slug}
	}
	return out, int32(min(all, math.MaxInt32)), nil //nolint:gosec // bounded above
}
