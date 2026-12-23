package bitbucketdc_test

import (
	"errors"
	"testing"

	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/bitbucketdc"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// TestUnitGitCredential checks that the server's fetch reads with the
// integration's own token, trimmed, as the username it names, and that a
// repository with no integration has none.
func TestUnitGitCredential(t *testing.T) {
	dc := bitbucketdc.New(bitbucketdc.Options{})
	in := integrationOf("https://bitbucket.example", " token\n")
	in.Settings.Username = "infraweave"
	c, err := dc.GitCredential(t.Context(), port.Repository{Namespace: "ACME", Name: "infra", Integration: &in})
	if err != nil || c.Username != "infraweave" || string(c.Token) != "token" {
		t.Errorf("GitCredential = %+v, %v", c, err)
	}
	if _, err := dc.GitCredential(t.Context(), port.Repository{Namespace: "ACME", Name: "infra"}); !errors.Is(
		err, port.ErrNoIntegration) {
		t.Errorf("GitCredential with no integration = %v", err)
	}
}
