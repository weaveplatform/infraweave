package gitlab_test

import (
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/gitfetch"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/gitlab"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/rawgit"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port/sourcetest"
	"github.com/weaveplatform/infraweave/internal/vcs/labrepo"
)

// TestE2EGitLabSourceContract runs the source contract against the
// vcs-provider-integration job's project on its GitLab container, and
// checks that the credential the server's fetch reads with, the
// integration's own token, reads that private project, and that the
// server's fetch with it packs a run's source archive that holds no
// credential.
func TestE2EGitLabSourceContract(t *testing.T) {
	lab := sourcetest.LabEnv(t, labrepo.EnvHost, labrepo.EnvToken, labrepo.EnvNamespace,
		labrepo.EnvRepository, labrepo.EnvOther, labrepo.EnvCAFile)
	roots, client := sourcetest.LabRoots(t, lab.CAFile)
	in := integrationOf(lab.Token, lab.Host)
	gl := gitlab.New(gitlab.Options{RootCAs: roots})
	repo := port.Repository{Namespace: lab.Namespace, Name: lab.Repository, Integration: &in}
	gone := repo
	gone.Name += "-gone"
	sourcetest.Run(t, gl, sourcetest.Lab(repo, gone))

	c, err := gl.GitCredential(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	clone := func(name string) string {
		return strings.TrimSuffix(lab.Host, "/") + "/" + lab.Namespace + "/" + name + ".git"
	}
	sourcetest.Scope(t, client, c, clone(lab.Repository), clone(lab.Other), true)
	sourcetest.ServerFetch(t, gitfetch.New(rawgit.Options{RootCAs: roots}), gl, sourcetest.Lab(repo, gone), c)
}
