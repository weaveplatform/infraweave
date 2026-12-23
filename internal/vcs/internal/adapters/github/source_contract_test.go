package github_test

import (
	"net/http"
	"testing"

	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/gitfetch"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/github"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/rawgit"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port/sourcetest"
	"github.com/weaveplatform/infraweave/internal/vcs/labrepo"
)

// TestE2EGitHubSourceContract runs the source contract against the
// vcs-provider-integration job's private repository on github.com,
// through the lab App; checks that the server's fetch token reads that
// repository and not another the App's installation reaches; and that
// the server's fetch with it packs a run's source archive that holds no
// credential.
func TestE2EGitHubSourceContract(t *testing.T) {
	lab := sourcetest.LabEnv(t, labrepo.EnvUser, labrepo.EnvToken, labrepo.EnvNamespace,
		labrepo.EnvRepository, labrepo.EnvOther)
	in := port.Integration{
		Provider: "GITHUB", Settings: port.Settings{AppID: lab.User}, Credential: []byte(lab.Token),
	}
	gh := github.New(github.Options{})
	repo := port.Repository{Namespace: lab.Namespace, Name: lab.Repository, Integration: &in}
	gone := repo
	gone.Name += "-gone"
	sourcetest.Run(t, gh, sourcetest.Lab(repo, gone))

	c, err := gh.GitCredential(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	clone := func(name string) string {
		return "https://github.com/" + lab.Namespace + "/" + name + ".git"
	}
	sourcetest.Scope(t, http.DefaultClient, c, clone(lab.Repository), clone(lab.Other), false)
	sourcetest.ServerFetch(t, gitfetch.New(rawgit.Options{}), gh, sourcetest.Lab(repo, gone), c)
}
