package integration_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/integration"
)

// listSpaces names the space team alone and lets the caller read the
// spaces in readable.
type listSpaces struct {
	accessapi.Spaces
	accessapi.Authorizer

	team     kernel.ULID
	readable []kernel.ULID
}

func (s listSpaces) Find(_ context.Context, _ kernel.AccountID, slug string) (kernel.ULID, error) {
	if slug != "team" {
		return kernel.ULID{}, accessapi.ErrNoSpace
	}
	return s.team, nil
}

func (s listSpaces) Authorize(_ context.Context, _ kernel.Principal, _ accessapi.Action, space kernel.ULID) (bool, error) {
	return slices.Contains(s.readable, space), nil
}

// TestUnitVCSProviders lists GITHUB first only for an account with its
// default GitHub App integration, then GIT and SHOWCASE, as the
// reference answers one GitHub integration; a space lists the same, and
// one the account lacks or the caller cannot read is a *Missing.
func TestUnitVCSProviders(t *testing.T) {
	ctx := t.Context()
	with, without := kernel.Principal{AccountID: kernel.NewAccountID()}, kernel.Principal{AccountID: kernel.NewAccountID()}
	store := &providerStore{rows: []integration.Integration{{
		Account: with.AccountID, ID: kernel.NewULID(), Provider: integration.GitHubEnterprise, IsDefault: true,
	}}}
	team := kernel.NewULID()
	spaces := listSpaces{team: team, readable: []kernel.ULID{with.AccountID.ULID, without.AccountID.ULID}}
	svc := integration.New(integration.Deps{Store: store, Spaces: spaces, Authz: spaces})

	for _, tc := range []struct {
		p    kernel.Principal
		want []string
	}{
		{with, []string{"GITHUB", "GIT", "SHOWCASE"}},
		{without, []string{"GIT", "SHOWCASE"}},
	} {
		if got, err := svc.Providers(ctx, tc.p); err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("Providers = %q, %v, want %q", got, err, tc.want)
		}
		if got, err := svc.ProvidersInSpace(ctx, tc.p, ""); err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("ProvidersInSpace(top) = %q, %v, want %q", got, err, tc.want)
		}
	}
	for _, slug := range []string{"absent", "team"} {
		if _, err := svc.ProvidersInSpace(ctx, with, slug); !errors.As(err, new(*integration.Missing)) {
			t.Errorf("ProvidersInSpace(%s) = %v, want a *integration.Missing", slug, err)
		}
	}
	store.fail = errors.New("lookup failed")
	if _, err := svc.ProvidersInSpace(ctx, with, ""); !errors.Is(err, store.fail) {
		t.Errorf("ProvidersInSpace when the store fails = %v, want its error", err)
	}
}
