package bitbucketdc

import (
	"bytes"
	"context"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// GitCredential is the integration's own access token, which the
// server's Git fetch of repo authenticates with as the username the
// integration names.
func (p *Provider) GitCredential(_ context.Context, repo port.Repository) (port.Credential, error) {
	if repo.Integration == nil {
		return port.Credential{}, fmt.Errorf("%w: %s/%s", ErrNoIntegration, repo.Namespace, repo.Name)
	}
	in := repo.Integration
	return port.Credential{
		Username: in.Settings.Username, Token: bytes.TrimSpace(bytes.Clone(in.Credential)),
	}, nil
}
