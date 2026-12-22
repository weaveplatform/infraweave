package http_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
)

func (s *store) ByID(_ context.Context, _ kernel.AccountID, id kernel.ULID) (port.Module, error) {
	for _, m := range s.rows {
		if m.ID == id {
			return m, nil
		}
	}
	return port.Module{}, port.ErrNotFound
}

// detached is a module's repository its integration no longer reaches.
type detached struct{ registryapi.ModuleSources }

func (detached) Resolve(context.Context, kernel.AccountID, kernel.ULID, string) (registryapi.Commit, error) {
	return registryapi.Commit{}, fmt.Errorf("vcs: the module's integration: %w", registryapi.ErrNoIntegration)
}

// noVersions is a version store that holds none.
type noVersions struct{ version.Store }

// TestUnitVersionProblems checks that a release of a module whose
// integration is gone answers 409 invalid-state.
func TestUnitVersionProblems(t *testing.T) {
	t.Parallel()
	ctx := signedIn(t)
	f := newFixture(t)
	f.create(ctx, t)
	v := version.New(version.Deps{Store: noVersions{}, Modules: f.store, DB: db{}})
	v.BindSources(detached{})
	_, err := f.srv.WithVersions(v).VersionCreate(ctx, api.VersionCreateRequestObject{
		ModuleId: "terraform-aws-vpc", Body: &api.VersionCreateRequest{Version: new("0.1.0")},
	})
	pe, ok := errors.AsType[*problem.Error](err)
	if !ok || pe.Problem.Status != 409 || pe.Problem.Type != problem.InvalidState.New("").Type {
		t.Errorf("VersionCreate without an integration = %v, want 409 invalid-state", err)
	}
}
