package integration

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// Showcase is the managed provider of the onboarding showcase, which a
// source names without an integration, as it names raw Git.
const Showcase = "SHOWCASE"

// Providers are the VCS providers a source in p's account may name:
// GITHUB when the account has its default GitHub App integration, then
// GIT and SHOWCASE, which every account may name.
func (s *Service) Providers(ctx context.Context, p kernel.Principal) ([]string, error) {
	ok, err := s.DefaultAvailable(ctx, p.AccountID, GitHub)
	if err != nil {
		return nil, err
	}
	if ok {
		return []string{GitHub, Git, Showcase}, nil
	}
	return []string{Git, Showcase}, nil
}

// ProvidersInSpace are the VCS providers a source in p's space slug may
// name, as Providers answers them; a space p cannot read is a *Missing.
func (s *Service) ProvidersInSpace(ctx context.Context, p kernel.Principal, slug string) ([]string, error) {
	if _, err := s.readable(ctx, p, slug); err != nil {
		return nil, err
	}
	return s.Providers(ctx, p)
}
