package bitbucketcloud

import "github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform/hosted"

// Settings name the lab's Bitbucket workspace and project and the API account.
type Settings struct {
	Workspace, Project, Email, Token string
}

// New binds the Bitbucket fixture to this run without contacting the provider.
func New(directory string, s Settings) *hosted.Provider {
	return &hosted.Provider{
		Tunnel: hosted.NewTunnel(directory, nil), Repositories: hosted.BitbucketRepos(s.Workspace, s.Project, s.Email, s.Token),
	}
}
