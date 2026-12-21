package assembly

import (
	"context"
	"errors"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/integration"
)

// ModuleIntegrations checks the integration a module's write names, the
// back edge internal/app binds in the registry: a module binds an
// integration under the rule a stack does.
func (d *Domain) ModuleIntegrations() registryapi.ModuleIntegrations {
	return moduleIntegrations{d.integrations}
}

// moduleIntegrations is the integrations service as the registry asks it,
// with its refusal as registryapi names it.
type moduleIntegrations struct{ svc *integration.Service }

func (m moduleIntegrations) Bindable(ctx context.Context, acct kernel.AccountID, space kernel.ULID, provider string, id kernel.ULID) error {
	err := m.svc.Bindable(ctx, acct, space, provider, id)
	if errors.Is(err, stacksapi.ErrNoIntegration) {
		return fmt.Errorf("%w: %w", registryapi.ErrNoIntegration, err)
	}
	return err //nolint:wrapcheck // the store names the read
}

func (m moduleIntegrations) DefaultAvailable(ctx context.Context, acct kernel.AccountID, provider string) (bool, error) {
	return m.svc.DefaultAvailable(ctx, acct, provider) //nolint:wrapcheck // the store names the lookup
}
