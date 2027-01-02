package trigger

import (
	"context"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// ModuleRef reads acct's module slug through the bound
// runsapi.ModuleOwners; runsapi.ErrNoModule when acct lacks it or while
// nothing reads modules.
func (s *Service) ModuleRef(ctx context.Context, acct kernel.AccountID, slug string) (runsapi.ModuleRef, error) {
	owners := s.moduleOwners()
	if owners == nil {
		return runsapi.ModuleRef{}, fmt.Errorf("%w: %s, no module reads are bound", runsapi.ErrNoModule, slug)
	}
	return owners.BySlug(ctx, acct, slug) //nolint:wrapcheck // the registry names the read
}
