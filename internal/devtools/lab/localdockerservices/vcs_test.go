package localdockerservices_test

import (
	"errors"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// section is a VCS that returns its vcs section, or err.
type section struct {
	vcs deployment.VCS
	err error
}

func (s section) Section() (deployment.VCS, error) { return s.vcs, s.err }

var errSection = errors.New("the vcs section file")

// gitlabVCS is a GitLab run's vcs section.
func gitlabVCS() deployment.VCS {
	return deployment.VCS{
		PublicURL: "https://run.trycloudflare.com", WebhookListen: "127.0.0.1:8765",
		HookJournals: "/work/vcs-provider-integration-hooks", TerraformRoot: "/work/test/terraform/hosted-vcs-providers/gitlab",
		TerraformData: "/work/run/provider/terraform/terraform-data", TerraformVariables: "/work/run/provider/terraform/variables.tfvars.json",
	}
}

func TestUnitAVCSMakesThePlatformVCS(t *testing.T) {
	h := newHost(t)
	p := h.platform(root(t))
	p.VCS = section{vcs: gitlabVCS()}
	if p.Name() != capabilityprofile.InfrastructureHostedVCSProviders {
		t.Errorf("named %s", p.Name())
	}
	r := up(t, h, p)
	if h.variables["kubernetes_enabled"] != false {
		t.Errorf("variables %v", h.variables)
	}
	d, err := p.Attach(t.Context(), r, journal.Deployment{Owner: r.Owner})
	if err != nil {
		t.Fatal(err)
	}
	if d.DeployedOn != capabilityprofile.InfrastructureHostedVCSProviders || d.Services == nil || d.Kubernetes != nil || d.VCS == nil || *d.VCS != gitlabVCS() {
		t.Fatalf("manifest %+v", d)
	}
	if runtime.GOOS != "windows" {
		if err := deployment.Write(filepath.Join(t.TempDir(), "acceptance.json"), &d); err != nil {
			t.Errorf("the vcs run's manifest is refused: %v", err)
		}
	}
	p.VCS = section{err: errSection}
	if _, err := p.Attach(t.Context(), r, journal.Deployment{Owner: r.Owner}); !errors.Is(err, errSection) {
		t.Errorf("Attach with an unreadable section = %v", err)
	}
}

func TestUnitAVCSPreflightReadsItsSectionAndAdmitsOptionalProviders(t *testing.T) {
	h := newHost(t)
	p := h.platform(root(t))
	p.VCS = section{vcs: gitlabVCS()}
	r, _ := newRun(t)
	r.Suite = suiteNamed(t, "local-machine/vcs-provider-integration")
	if len(r.Suite.OptionalVersionControlProviders) == 0 {
		t.Fatal("the vcs-provider-integration capability profile declares no optional provider")
	}
	if _, err := p.Preflight(t.Context(), r); err != nil {
		t.Fatalf("Preflight of the vcs-provider-integration capability profile = %v", err)
	}
	p.VCS = section{err: errSection}
	if _, err := p.Preflight(t.Context(), r); !errors.Is(err, localdockerservices.ErrPrerequisite) || !errors.Is(err, errSection) {
		t.Errorf("Preflight with an unreadable section = %v", err)
	}
	if h.ran("terraform apply") {
		t.Error("a preflight applied the root")
	}
}
