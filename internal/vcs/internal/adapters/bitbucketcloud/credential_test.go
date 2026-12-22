package bitbucketcloud_test

import (
	"errors"
	"testing"

	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/bitbucketcloud"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// TestUnitGitCredential checks that the server's fetch reads with the
// integration's API token as APITokenUser, and that a repository with no
// integration has none.
func TestUnitGitCredential(t *testing.T) {
	bb := bitbucketcloud.New(bitbucketcloud.Options{})
	in := integrationOf("dev@example.com", "token")
	c, err := bb.GitCredential(t.Context(), port.Repository{Namespace: "acme", Name: "infra", Integration: &in})
	if err != nil || c.Username != bitbucketcloud.APITokenUser || string(c.Token) != "token" {
		t.Errorf("GitCredential = %+v, %v", c, err)
	}
	if _, err := bb.GitCredential(t.Context(), port.Repository{Namespace: "acme", Name: "infra"}); !errors.Is(
		err, port.ErrNoIntegration) {
		t.Errorf("GitCredential with no integration = %v", err)
	}
}
