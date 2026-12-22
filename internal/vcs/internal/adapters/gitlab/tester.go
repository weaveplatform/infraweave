package gitlab

import (
	"context"
	"slices"
	"strings"

	gitlab "gitlab.com/gitlab-org/api/client-go"

	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// scope is the token scope infraweave needs: GitLab has none narrower
// that writes commit statuses, merge request comments and environments.
const scope = "api"

// Test checks that in's token reaches its host and holds the api scope.
// A token that cannot be read fails both checks, with the reason.
func (p *Provider) Test(ctx context.Context, in port.Integration) ([]port.Check, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	failed := func(reason string) []port.Check {
		return []port.Check{
			{Type: port.CheckConnection, Reason: reason},
			{Type: port.CheckPermissions, Reason: "The token could not be read."},
		}
	}
	c, _, err := p.client(in)
	if err != nil {
		return failed(err.Error()), nil
	}
	if _, resp, err := c.Users.CurrentUser(gitlab.WithContext(ctx)); err != nil {
		return failed(classify(resp, err, "user").Error()), nil
	}
	var reasons []string
	switch tok, resp, err := c.PersonalAccessTokens.GetSinglePersonalAccessToken(
		gitlab.WithContext(ctx)); {
	case err != nil:
		reasons = append(reasons, "The token's scopes could not be read: "+
			classify(resp, err, "token").Error()+".")
	case !slices.Contains(tok.Scopes, scope):
		reasons = append(reasons, "The token lacks the "+scope+" scope.")
	}
	return []port.Check{
		{Type: port.CheckConnection, Passed: true},
		{
			Type:   port.CheckPermissions,
			Passed: len(reasons) == 0,
			Reason: strings.Join(reasons, " "),
		},
	}, nil
}
