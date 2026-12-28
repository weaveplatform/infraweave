package module

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// BindWebhooks binds the events domain's webhooks of modules: r reads them
// and d deletes a module's with it. internal/app hands them to the registry
// once the events domain is constructed.
func (s *Service) BindWebhooks(r stacksapi.WebhookReader, d registryapi.ModuleDeletes) {
	s.webhooks, s.deletes = r, d
}

// Webhooks reads m's webhooks; none before BindWebhooks.
func (s *Service) Webhooks(ctx context.Context, m port.Module) ([]stacksapi.Webhook, error) {
	if s.webhooks == nil {
		return nil, nil
	}
	all, err := s.webhooks.Webhooks(ctx, m.Account, []kernel.ULID{m.ID})
	return all[m.ID], err //nolint:wrapcheck // the events domain names the read
}
