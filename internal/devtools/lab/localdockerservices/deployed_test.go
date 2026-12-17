package localdockerservices_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// server is a Deployed that records its hooks in order and fails the one
// fail names.
type server struct {
	hooks    []string
	fail     string
	services localdockerservices.Services
}

var errHook = errors.New("the deployed server's hook failed")

func (s *server) hook(name string) error {
	s.hooks = append(s.hooks, name)
	if s.fail == name {
		return errHook
	}
	return nil
}

func (s *server) Prepare(_ context.Context, r testinfrastructure.Run, v *localdockerservices.Variables) error {
	for _, service := range []string{pki.Dex, pki.Server} {
		if _, err := os.Stat(filepath.Join(r.Directory, localdockerservices.PKIDirectory, pki.CertificateOf(service))); err != nil {
			return err
		}
	}
	v.Dex = &localdockerservices.DexVariables{Image: "dex", Issuer: "https://dex:5556", ClientID: "infraweave-lab"}
	v.Server = &localdockerservices.ServerVariables{Image: "sha256:" + strings.Repeat("0", 64)}
	return s.hook("prepare")
}

func (s *server) Start(_ context.Context, r testinfrastructure.Run, sv localdockerservices.Services) (deployment.Platform, error) {
	s.services = sv
	return deployment.Platform{
		Provider: string(capabilityprofile.InfrastructureLocalDockerServices), PublicURL: "https://127.0.0.1:8443",
		CAFile: filepath.Join(r.Directory, localdockerservices.PKIDirectory, pki.CA), Organization: "iwlab-0000000000",
		Account: "acme", KeyFiles: map[string]string{"accountAdmin": filepath.Join(r.Directory, "keys", "accountAdmin.json")},
	}, s.hook("start")
}

func (s *server) Finish(context.Context, testinfrastructure.Run) error { return s.hook("finish") }
func (s *server) Diagnostics(context.Context, testinfrastructure.Run) error {
	return s.hook("diagnostics")
}
func (s *server) Remove(context.Context, testinfrastructure.Run) error { return s.hook("remove") }

// deployedRun is a run of a capability profile of target deployed.
func deployedRun(t *testing.T) testinfrastructure.Run {
	t.Helper()
	r, _ := newRun(t)
	r.Suite = suiteNamed(t, "local-machine/deployed-server-journeys")
	return r
}

func TestUnitADeployedSuiteDeploysItsServerBesideTheServicesAndFinishesItBeforeDown(t *testing.T) {
	h := newHost(t)
	h.services = &services{answers: []string{"200"}}
	p := h.platform(root(t))
	s := &server{}
	p.Deployed = s
	r := deployedRun(t)
	if _, err := p.Preflight(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	j, err := p.Up(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	if h.variables["dex"] == nil || h.variables["server"] == nil {
		t.Errorf("the root's variables %v name no Dex or server", h.variables)
	}
	if s.services.Server == nil || s.services.Server.Container != strings.Repeat("f", 64) || s.services.Dex == nil {
		t.Errorf("Start was handed %+v", s.services)
	}
	d, err := p.Attach(t.Context(), r, j)
	if err != nil {
		t.Fatal(err)
	}
	if d.Platform == nil || d.Platform.Provider != "local-docker-services" || d.Services.Dex == nil || d.Services.Gitea.NetworkURL != "https://gitea:3000" {
		t.Fatalf("manifest %+v", d)
	}
	if err := deployment.Write(filepath.Join(t.TempDir(), "acceptance.json"), &d); err != nil {
		t.Errorf("the deployed run's manifest is refused: %v", err)
	}
	if err := p.Diagnostics(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	if err := p.Finish(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	c, err := p.Down(t.Context(), r)
	if err != nil || !c.Passed {
		t.Fatalf("Down = %+v, %v", c, err)
	}
	if want := []string{"prepare", "start", "diagnostics", "finish", "finish", "remove"}; !slices.Equal(s.hooks, want) {
		t.Errorf("hooks %v; want %v", s.hooks, want)
	}
}

func TestUnitAProcessSuiteNeverReachesTheDeployedServer(t *testing.T) {
	h := newHost(t)
	p := h.platform(root(t))
	s := &server{}
	p.Deployed = s
	r := up(t, h, p)
	if h.variables["dex"] != nil || h.variables["server"] != nil {
		t.Errorf("a target process run's variables %v name Dex or a server", h.variables)
	}
	d, err := p.Attach(t.Context(), r, journal.Deployment{Owner: r.Owner})
	if err != nil || d.Platform != nil || d.Services.Dex != nil {
		t.Fatalf("manifest %+v, %v", d, err)
	}
	if err := p.Diagnostics(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(s.hooks, "prepare") || slices.Contains(s.hooks, "start") || slices.Contains(s.hooks, "diagnostics") {
		t.Errorf("hooks %v", s.hooks)
	}
}

func TestUnitADeployedSuiteNeedsADeployedServerOnDockerServices(t *testing.T) {
	h := newHost(t)
	r := deployedRun(t)
	p := h.platform(root(t))
	if _, err := p.Preflight(t.Context(), r); !errors.Is(err, localdockerservices.ErrPrerequisite) || !strings.Contains(err.Error(), "does not deploy") {
		t.Errorf("Preflight without a Deployed = %v", err)
	}
	p.Deployed = &server{}
	p.VCS = section{vcs: gitlabVCS()}
	if _, err := p.Preflight(t.Context(), r); !errors.Is(err, localdockerservices.ErrPrerequisite) {
		t.Errorf("Preflight on vcs = %v", err)
	}
	if h.ran("terraform apply") {
		t.Error("a refused preflight applied the root")
	}
}

func TestUnitAFailedDeployedHookFailsTheRun(t *testing.T) {
	for hook, applied := range map[string]bool{"prepare": false, "start": true} {
		t.Run(hook, func(t *testing.T) {
			h := newHost(t)
			h.services = &services{answers: []string{"200"}}
			p := h.platform(root(t))
			p.Deployed = &server{fail: hook}
			if _, err := p.Up(t.Context(), deployedRun(t)); !errors.Is(err, errHook) || h.ran("terraform apply") != applied {
				t.Fatalf("Up with a failed %s = %v; applied %t", hook, err, h.ran("terraform apply"))
			}
		})
	}
	h := newHost(t)
	h.services = &services{answers: []string{"200"}}
	p := h.platform(root(t))
	s := &server{fail: "diagnostics"}
	p.Deployed = s
	r := deployedRun(t)
	if err := p.Diagnostics(t.Context(), r); !errors.Is(err, errHook) {
		t.Errorf("Diagnostics = %v", err)
	}
}

// Offboarding needs the server, so Down finishes a run whose gherkin feature scenarios
// ended first; a failed finish or removal fails Down, yet the root is
// destroyed and its absence read back.
func TestUnitDownFinishesTheServerBeforeTheDestroyAndRemovesItAfter(t *testing.T) {
	for _, hook := range []string{"finish", "remove"} {
		t.Run(hook, func(t *testing.T) {
			h := newHost(t)
			h.services = &services{answers: []string{"200"}}
			p := h.platform(root(t))
			s := &server{fail: hook}
			p.Deployed = s
			r := deployedRun(t)
			if _, err := p.Up(t.Context(), r); err != nil {
				t.Fatal(err)
			}
			c, err := p.Down(t.Context(), r)
			if !errors.Is(err, errHook) || !h.ran("terraform destroy") || !c.Passed {
				t.Errorf("Down with a failed %s = %+v, %v", hook, c, err)
			}
			if want := []string{"prepare", "start", "finish", "remove"}; !slices.Equal(s.hooks, want) {
				t.Errorf("hooks %v; want %v", s.hooks, want)
			}
		})
	}
}

// bare is a Deployed that sets no variables, so the root deploys neither
// Dex nor a server.
type bare struct{ server }

func (b *bare) Prepare(context.Context, testinfrastructure.Run, *localdockerservices.Variables) error {
	return b.hook("prepare")
}

func TestUnitADeployedSuiteRefusesAnOutputWithoutItsServer(t *testing.T) {
	h := newHost(t)
	h.services = &services{answers: []string{"200"}}
	p := h.platform(root(t))
	b := &bare{}
	p.Deployed = b
	if _, err := p.Up(t.Context(), deployedRun(t)); !errors.Is(err, localdockerservices.ErrOutput) || slices.Contains(b.hooks, "start") {
		t.Fatalf("Up with no server in the output = %v; hooks %v", err, b.hooks)
	}
}
