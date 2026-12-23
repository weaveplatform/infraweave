package assembly

import (
	"context"
	"errors"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// ModuleStars answers the stacks domain's star on an ID that names a
// module and no stack.
func (d *Domain) ModuleStars() stacksapi.ModuleStars { return moduleStars{d} }

type moduleStars struct{ d *Domain }

func (m moduleStars) SetStar(ctx context.Context, p kernel.Principal, module string, star bool) (string, error) {
	mod, err := m.d.svc.SetStar(ctx, p, module, star)
	if errors.Is(err, port.ErrNotFound) {
		return "", stacksapi.ErrNotFound
	}
	if err != nil {
		return "", err //nolint:wrapcheck // the store names the write
	}
	return mod.Name, nil
}
