package bitbucketdc_test

import (
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/bitbucketdc"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port/sourcetest"
	"github.com/weaveplatform/infraweave/internal/vcs/labrepo"
)

// TestE2EBitbucketDataCenterSourceContract runs the source contract
// against the vcs-provider-integration job's repository on its Bitbucket Data Center container, and checks
// that a run's repository access token reads that repository and not
// another the integration reaches, and nothing once revoked.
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

	c, err := dc.Mint(t.Context(), repo, "infraweave-run-lab", time.Now().Add(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	clone := func(name string) string {
		return strings.TrimSuffix(lab.Host, "/") + "/scm/" + strings.ToLower(lab.Namespace) +
			"/" + name + ".git"
	}
	sourcetest.Scope(t, client, c, clone(lab.Repository), clone(lab.Other), false)
	if err := dc.Revoke(t.Context(), repo, c.ID); err != nil {
		t.Fatal(err)
	}
	if ok, err := sourcetest.Reads(
		t.Context(),
		client,
		clone(lab.Repository),
		c,
	); ok ||
		err != nil {
		t.Errorf("a revoked token reads = %t, %v", ok, err)
	}
}
