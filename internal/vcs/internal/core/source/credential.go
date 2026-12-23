package source

import (
	"context"
	"errors"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// ErrNoCredential reports a provider whose repositories the server
// fetches through an integration, that gives the fetch no credential.
var ErrNoCredential = errors.New("vcs: the provider gives the server's fetch no credential")

// fetchCredential is the credential the server's Git fetch of repo, for
// owner, reads it with: its integration's, as src gives it. It never
// leaves the vcs domain.
//
// ref: decision 0012 § "Source access for runs"
func (s *Service) fetchCredential(ctx context.Context, src port.Source, repo port.Repository, owner string) (*port.Credential, error) {
	g, ok := src.(port.GitCredentials)
	if !ok {
		return nil, fmt.Errorf("%w: %s for %s", ErrNoCredential, repo.Integration.Provider, owner)
	}
	c, err := g.GitCredential(ctx, repo)
	if err != nil {
		return nil, fmt.Errorf("vcs: the credential of %s's fetch: %w", owner, err)
	}
	return &c, nil
}

// Release implements runsapi.RunSources: it deletes the run's source
// archive, in the transaction ctx carries, which a run that never had
// one, such as a local preview's, does not hold.
func (s *Service) Release(ctx context.Context, acct kernel.AccountID, run kernel.ULID) error {
	if s.objects == nil {
		return nil
	}
	//nolint:wrapcheck // blobs names the write
	return s.objects.Delete(ctx, objectstore.Sources, archiveKey(acct, run))
}
