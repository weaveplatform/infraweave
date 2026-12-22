package azuredevops_test

import (
	"errors"
	"testing"

	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/azuredevops"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// TestUnitGitCredential checks that the server's fetch reads with the
// integration's personal access token as PATUser, and that a repository
// with no integration has none.
func TestUnitGitCredential(t *testing.T) {
	ado := azuredevops.New(azuredevops.Options{})
	in := integrationOf("https://dev.azure.com/acme", "pat", "Platform")
	c, err := ado.GitCredential(t.Context(), port.Repository{Namespace: "Platform", Name: "infra", Integration: &in})
	if err != nil || c.Username != azuredevops.PATUser || string(c.Token) != "pat" {
		t.Errorf("GitCredential = %+v, %v", c, err)
	}
	if _, err := ado.GitCredential(t.Context(), port.Repository{Namespace: "Platform", Name: "infra"}); !errors.Is(
		err, port.ErrNoIntegration) {
		t.Errorf("GitCredential with no integration = %v", err)
	}
}
