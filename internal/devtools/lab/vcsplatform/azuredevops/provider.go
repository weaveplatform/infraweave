package azuredevops

import (
	"fmt"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform/hosted"
)

// Settings identify the lab's Azure DevOps organization, project and API PAT.
type Settings struct {
	Organization, Project, Token string
}

// New binds the Azure DevOps fixture without contacting the provider.
func New(directory string, s Settings) (*hosted.Provider, error) {
	repos, err := hosted.AzureRepos(s.Organization, s.Project, s.Token)
	if err != nil {
		return nil, fmt.Errorf("configure Azure DevOps repository scope: %w", err)
	}
	return &hosted.Provider{Tunnel: hosted.NewTunnel(directory, nil), Repositories: repos}, nil
}
