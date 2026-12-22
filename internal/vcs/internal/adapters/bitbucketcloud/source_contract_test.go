package bitbucketcloud_test

import (
	"net/http"
	"testing"

	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/bitbucketcloud"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port/sourcetest"
	"github.com/weaveplatform/infraweave/internal/vcs/labrepo"
)

// TestE2EBitbucketCloudSourceContract runs the source contract against the
// vcs-provider-integration job's repository on bitbucket.org, and checks
// that the credential the server's fetch reads with, the integration's
// own token, reads it and every other repository the integration reaches.
func TestE2EBitbucketCloudSourceContract(t *testing.T) {
	lab := sourcetest.LabEnv(t, labrepo.EnvUser, labrepo.EnvToken, labrepo.EnvNamespace,
		labrepo.EnvRepository, labrepo.EnvOther)
	in := integrationOf(lab.User, lab.Token)
	bb := bitbucketcloud.New(bitbucketcloud.Options{})
	repo := port.Repository{Namespace: lab.Namespace, Name: lab.Repository, Integration: &in}
	gone := repo
	gone.Name += "-gone"
	sourcetest.Run(t, bb, sourcetest.Lab(repo, gone))

	c, err := bb.GitCredential(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	clone := func(name string) string {
		return "https://bitbucket.org/" + lab.Namespace + "/" + name + ".git"
	}
	sourcetest.Scope(t, http.DefaultClient, c, clone(lab.Repository), clone(lab.Other), true)
}
