package module

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// BindEventIntegrations binds the events domain: r reads the webhooks and
// chat channels of modules and d deletes a module's with it. internal/app
// hands them to the registry once the events domain is constructed.
func (s *Service) BindEventIntegrations(r stacksapi.EventIntegrations, d registryapi.ModuleDeletes) {
	s.events, s.deletes = r, d
}

// EventIntegrations reads m's webhooks and the names of the chat channels
// subscribed to it; none before BindEventIntegrations.
func (s *Service) EventIntegrations(ctx context.Context, m port.Module) ([]stacksapi.Webhook, stacksapi.ChatChannels, error) {
	if s.events == nil {
		return nil, stacksapi.ChatChannels{}, nil
	}
	hooks, err := s.events.Webhooks(ctx, m.Account, []kernel.ULID{m.ID})
	if err != nil {
		return nil, stacksapi.ChatChannels{}, err //nolint:wrapcheck // the events domain names the read
	}
	channels, err := s.events.ChatChannels(ctx, m.Account, []kernel.ULID{m.ID})
	return hooks[m.ID], channels[m.ID], err //nolint:wrapcheck // as above
}
