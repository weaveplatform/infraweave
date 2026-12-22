package azuredevops_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/azuredevops"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/gitfetch"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/rawgit"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port/sourcetest"
	"github.com/weaveplatform/infraweave/internal/vcs/labrepo"
)

// TestE2EAzureDevOpsSourceContract runs the source contract against the
// vcs-provider-integration job's repository on dev.azure.com, and checks
// that the credential the server's fetch reads with, the integration's
// own token, reads it and every other repository the integration reaches,
// and that the server's fetch with it, through a full clone, packs a
// run's source archive of the private repository that holds no
// credential.
func TestE2EAzureDevOpsSourceContract(t *testing.T) {
	lab := sourcetest.LabEnv(t, labrepo.EnvHost, labrepo.EnvToken, labrepo.EnvNamespace,
		labrepo.EnvRepository, labrepo.EnvOther)
	in := integrationOf(lab.Host, lab.Token, lab.Namespace)
	ado := azuredevops.New(azuredevops.Options{})
	repo := port.Repository{Namespace: lab.Namespace, Name: lab.Repository, Integration: &in}
	gone := repo
	gone.Name += "-gone"
	sourcetest.Run(t, ado, sourcetest.Lab(repo, gone))

	c, err := ado.GitCredential(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	clone := func(name string) string {
		return strings.TrimSuffix(lab.Host, "/") + "/" + lab.Namespace + "/_git/" + name
	}
	sourcetest.Scope(t, http.DefaultClient, c, clone(lab.Repository), clone(lab.Other), true)
	sourcetest.ServerFetch(t, gitfetch.New(rawgit.Options{}), ado, sourcetest.Lab(repo, gone), c)
}
