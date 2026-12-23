package githubapp

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/go-github/v93/github"
)

// TokenSource answers an installation token that is still valid.
type TokenSource func(ctx context.Context) (string, error)

// tokenMargin is how long before its expiry a token is replaced, so a
// request that carries it is answered while it lasts.
const tokenMargin = 5 * time.Minute

// InstallationTokens mints tokens of the App's installation on
// organization for repository alone, with the two permissions the lab
// verifies the product's feedback with: Checks read, and Pull requests
// write, which opens a pull request, comments on it and reads both.
func InstallationTokens(appID string, privateKey []byte, organization, repository string) (TokenSource, error) {
	return InstallationTokensAt(appID, privateKey, organization, repository, "")
}

// InstallationTokensAt is InstallationTokens reaching the GitHub API at
// base, a URL ending in a slash, or at api.github.com when base is empty.
func InstallationTokensAt(appID string, privateKey []byte, organization, repository, base string) (TokenSource, error) {
	hooks, err := NewAppHooksAt(appID, privateKey, base)
	if err != nil {
		return nil, err
	}
	apps := hooks.(*appClient).client.Apps //nolint:forcetypeassert // the client NewAppHooksAt makes
	var (
		mu    sync.Mutex
		token *github.InstallationToken
	)
	return func(ctx context.Context) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		if token != nil && time.Until(token.GetExpiresAt().Time) > tokenMargin {
			return token.GetToken(), nil
		}
		installation, _, err := apps.GetOrganizationInstallation(ctx, organization)
		if err != nil {
			return "", refused("read the organization's installation", err)
		}
		minted, _, err := apps.CreateInstallationToken(ctx, installation.GetID(), &github.InstallationTokenOptions{
			Repositories: []string{repository},
			Permissions:  &github.InstallationPermissions{Checks: new("read"), PullRequests: new("write")},
		})
		if err != nil {
			return "", refused("mint an installation token with checks=read and pull_requests=write", err)
		}
		token = minted
		return token.GetToken(), nil
	}, nil
}

// refused is ErrInstallation with GitHub's status and message, which says
// which permission the installation lacks, and no request URL.
func refused(op string, err error) error {
	if answer, ok := errors.AsType[*github.ErrorResponse](err); ok && answer.Response != nil {
		return fmt.Errorf("%w: %s: %d: %s", ErrInstallation, op, answer.Response.StatusCode, answer.Message)
	}
	return fmt.Errorf("%w: %s: GitHub did not answer", ErrInstallation, op)
}
