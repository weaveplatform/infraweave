package gitlab_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/gitlab"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port/sourcetest"
	"github.com/weaveplatform/infraweave/internal/vcs/labrepo"
)

// TestE2EGitLabSourceContract runs the source contract against the
// vcs-provider-integration job's project, on its GitLab container or the
// lab's group on gitlab.com, and checks the run's credential each grants.
// The container is self-managed and mints a project access token, which
// reads that project and not another the integration reaches, and nothing
// once revoked. The lab's gitlab.com group is on GitLab Free, which grants
// no project access token, so Mint is ErrFreeTier and the run is lent the
// integration's own token, which reads both projects.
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

	clone := func(name string) string {
		return strings.TrimSuffix(lab.Host, "/") + "/" + lab.Namespace + "/" + name + ".git"
	}
	c, err := gl.Mint(t.Context(), repo, "infraweave-run-lab", time.Now().Add(24*time.Hour))
	if strings.TrimSuffix(lab.Host, "/") == "https://gitlab.com" {
		if !errors.Is(err, gitlab.ErrFreeTier) {
			t.Fatalf("minting on the lab's gitlab.com group = %+v, %v; want ErrFreeTier", c, err)
		}
		sourcetest.Scope(t, client, gl.Lend(in), clone(lab.Repository), clone(lab.Other), true)
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	sourcetest.Scope(t, client, c, clone(lab.Repository), clone(lab.Other), false)
	if err := gl.Revoke(t.Context(), repo, c.ID); err != nil {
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
