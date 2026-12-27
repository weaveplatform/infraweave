package pullrequest

import (
	"context"
	"errors"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/integration"
)

// gitHubAPI is github.com's API host, which an integration that names no
// user-facing host holds as one.
const gitHubAPI = "https://api.github.com"

// publicHosts are the web hosts of the providers' public services, which
// an integration that names no host uses.
//
// ref: Spacelift as observed, 2026-12-24
var publicHosts = map[string]string{
	integration.GitHubEnterprise: "https://github.com",
	"GITLAB":                     "https://gitlab.com",
	integration.BitbucketCloud:   "https://bitbucket.org",
}

// WebHosts reads the web host of each stack's current binding, each binding
// once.
func (s *Service) WebHosts(ctx context.Context, acct kernel.AccountID, stacks []stacksapi.Settings) (map[kernel.ULID]string, error) {
	type binding struct {
		provider    string
		integration kernel.ULID
	}
	out, seen := map[kernel.ULID]string{}, map[binding]string{}
	for _, stack := range stacks {
		if stack.VCSDetached {
			continue
		}
		key := binding{provider: stack.Provider}
		if stack.VCSIntegration != nil {
			key.integration = *stack.VCSIntegration
		}
		host, ok := seen[key]
		if !ok {
			var err error
			if host, err = s.webHost(ctx, acct, stack.Provider, stack.VCSIntegration); err != nil {
				return nil, err
			}
			seen[key] = host
		}
		if host != "" {
			out[stack.ID] = host
		}
	}
	return out, nil
}

// webHost is the web host of acct's integration id, or its provider's
// default when id is nil; empty when there is none.
func (s *Service) webHost(ctx context.Context, acct kernel.AccountID, provider string, id *kernel.ULID) (string, error) {
	in, found, err := s.d.Integrations.Binding(ctx, acct, provider, id)
	if err != nil {
		return "", fmt.Errorf("vcs: read the integration's web host: %w", err)
	}
	if host := in.Settings.UserFacingHost; !found || (host != "" && host != gitHubAPI) {
		return host, nil
	}
	return publicHosts[in.Provider], nil
}

// WebHost reads the web host of module's current binding, as WebHosts does
// a stack's.
func (m Modules) WebHost(ctx context.Context, acct kernel.AccountID, module registryapi.Module) (string, error) {
	if m.s.d.Modules == nil {
		return "", fmt.Errorf("%w: the module registry is unavailable", kernel.ErrUnavailable)
	}
	src, err := m.s.d.Modules.Source(ctx, acct, module.ID)
	if errors.Is(err, registryapi.ErrNotFound) || err == nil && src.Detached {
		return "", nil
	} else if err != nil {
		return "", fmt.Errorf("vcs: read module host source: %w", err)
	}
	return m.s.webHost(ctx, acct, src.Provider, src.Integration)
}
