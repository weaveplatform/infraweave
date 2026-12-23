package bitbucketdc_test

import (
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/bitbucketdc"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/gitfetch"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/rawgit"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port/sourcetest"
	"github.com/weaveplatform/infraweave/internal/vcs/labrepo"
)

// TestE2EBitbucketDataCenterSourceContract runs the source contract
// against the vcs-provider-integration job's repository on its Bitbucket
// Data Center container, and checks that the credential the server's
// fetch reads with, the integration's own token, reads that private
// repository, and that the server's fetch with it packs a run's source
// archive that holds no credential.
func TestE2EBitbucketDataCenterSourceContract(t *testing.T) {
	lab := sourcetest.LabEnv(t, labrepo.EnvHost, labrepo.EnvToken, labrepo.EnvNamespace,
		labrepo.EnvRepository, labrepo.EnvOther, labrepo.EnvCAFile)
	roots, client := sourcetest.LabRoots(t, lab.CAFile)
	in := integrationOf(lab.Host, lab.Token)
	dc := bitbucketdc.New(bitbucketdc.Options{RootCAs: roots})
	repo := port.Repository{Namespace: lab.Namespace, Name: lab.Repository, Integration: &in}
	gone := repo
	gone.Name += "-gone"
	sourcetest.Run(t, dc, sourcetest.Lab(repo, gone))

	c, err := dc.GitCredential(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	clone := func(name string) string {
		return strings.TrimSuffix(lab.Host, "/") + "/scm/" + strings.ToLower(lab.Namespace) +
			"/" + name + ".git"
	}
	sourcetest.Scope(t, client, c, clone(lab.Repository), clone(lab.Other), true)
	sourcetest.ServerFetch(t, gitfetch.New(rawgit.Options{RootCAs: roots}), dc, sourcetest.Lab(repo, gone), c)
}
