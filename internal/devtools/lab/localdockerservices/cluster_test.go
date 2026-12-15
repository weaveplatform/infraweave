package localdockerservices_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// cluster records the services it waited for and the runs it diagnosed,
// failing the step fail names.
type cluster struct {
	mu        sync.Mutex
	ready     []localdockerservices.Services
	diagnosed []string
	fail      string
	// h, when set, records whether the services were applied when Ready
	// ran.
	h       *host
	applied bool
}

var errCluster = errors.New("the cluster step failed")

func (c *cluster) Ready(_ context.Context, _ testinfrastructure.Run, s localdockerservices.Services) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ready = append(c.ready, s)
	if c.h != nil {
		c.h.mu.Lock()
		c.applied = c.h.applied
		c.h.mu.Unlock()
	}
	if c.fail == "ready" {
		return errCluster
	}
	return nil
}

func (c *cluster) Diagnostics(_ context.Context, r testinfrastructure.Run) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.diagnosed = append(c.diagnosed, r.Directory)
	if c.fail == "diagnostics" {
		return errCluster
	}
	return nil
}

func clusterPlatform(t *testing.T, h *host) (*localdockerservices.Provisioner, *cluster) {
	t.Helper()
	p := h.platform(root(t))
	c := &cluster{h: h}
	p.Cluster = c
	return p, c
}

func TestUnitAClusterMakesThePlatformKubeCluster(t *testing.T) {
	h := newHost(t)
	p, c := clusterPlatform(t, h)
	if p.Name() != capabilityprofile.InfrastructureLocalK3sCluster || h.platform(root(t)).Name() != capabilityprofile.InfrastructureLocalDockerServices {
		t.Errorf("names %s and %s", p.Name(), h.platform(root(t)).Name())
	}
	r := up(t, h, p)
	if h.variables["kubernetes_enabled"] != true {
		t.Errorf("variables %v", h.variables)
	}
	if len(c.ready) != 1 || c.ready[0].Kubernetes == nil || c.ready[0].Owner != r.Owner || !c.applied {
		t.Fatalf("the cluster waited for %+v; applied %t", c.ready, c.applied)
	}
	d, err := p.Attach(t.Context(), r, journal.Deployment{Owner: r.Owner})
	if err != nil {
		t.Fatal(err)
	}
	if d.DeployedOn != capabilityprofile.InfrastructureLocalK3sCluster || d.Kubernetes == nil || *d.Kubernetes != *c.ready[0].Kubernetes ||
		d.Kubernetes.Namespace != deployment.KubernetesNamespace(r.Owner) {
		t.Errorf("manifest %+v", d)
	}
}

func TestUnitAKubeClusterRunFailsWithTheClusterItCannotReady(t *testing.T) {
	h := newHost(t)
	h.services = &services{answers: []string{"200"}}
	p, c := clusterPlatform(t, h)
	c.fail = "ready"
	r, _ := newRun(t)
	j, err := p.Up(t.Context(), r)
	if !errors.Is(err, errCluster) || !strings.HasPrefix(err.Error(), "kubernetes: ") || j.Owner != r.Owner {
		t.Fatalf("Up = %+v, %v", j, err)
	}
	if !h.ran("docker exec") {
		t.Error("the cluster was waited for before the services were ready")
	}
}

func TestUnitAnOutputThatDisagreesWithThePlatformIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name, output string
		cluster      bool
	}{
		{"local-k3s-cluster without a cluster", "without", true},
		{"local-docker-services with a cluster", "with", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHost(t)
			h.cluster = tc.output
			h.services = &services{answers: []string{"200"}}
			p := h.platform(root(t))
			c := &cluster{}
			if tc.cluster {
				p.Cluster = c
			}
			r, _ := newRun(t)
			if _, err := p.Up(t.Context(), r); !errors.Is(err, localdockerservices.ErrOutput) || len(c.ready) != 0 {
				t.Errorf("Up = %v; the cluster waited %d times", err, len(c.ready))
			}
		})
	}
}

func TestUnitKubeClusterDiagnosticsAddTheClusters(t *testing.T) {
	h := newHost(t)
	p, c := clusterPlatform(t, h)
	r, _ := newRun(t)
	if err := p.Diagnostics(t.Context(), r); err != nil || !slices.Equal(c.diagnosed, []string{r.Directory}) {
		t.Errorf("Diagnostics = %v; diagnosed %v", err, c.diagnosed)
	}
	c.fail = "diagnostics"
	if err := p.Diagnostics(t.Context(), r); !errors.Is(err, errCluster) {
		t.Errorf("Diagnostics = %v", err)
	}
}

func TestUnitAKubeClusterPreflightNamesItsPlatform(t *testing.T) {
	h := newHost(t)
	p, _ := clusterPlatform(t, h)
	r, _ := newRun(t)
	r.Suite.OptionalVersionControlProviders = []string{"aws"}
	if _, err := p.Preflight(t.Context(), r); !errors.Is(err, localdockerservices.ErrPrerequisite) || !strings.Contains(err.Error(), "nothing on local-k3s-cluster") {
		t.Errorf("Preflight = %v", err)
	}
}

func TestUnitVerifyAddsTheClusterControlForADeploymentWithACluster(t *testing.T) {
	h := newHost(t)
	p, _ := clusterPlatform(t, h)
	r := deployed(t, h, p)
	v, err := p.Verify(t.Context(), testinfrastructure.Run{Directory: r.Directory})
	if !errors.Is(err, localdockerservices.ErrControl) ||
		controls(v) != "manifest ok, readiness ok, stateOwnership ok, ownedResources ok, cluster failed" ||
		!strings.Contains(v.Controls[4].Error, "Docker inspection") && !strings.Contains(v.Controls[4].Error, "no single Docker container") {
		t.Errorf("Verify = %s, %v; %+v", controls(v), err, v.Controls)
	}
}

func TestUnitDockerCommandNamesTheCommandThatFailed(t *testing.T) {
	h := newHost(t)
	h.dockerDown = true
	if _, err := h.platform(root(t)).DockerCommand(t.Context(), "pause", "cluster"); err == nil || !strings.HasPrefix(err.Error(), "docker pause: ") {
		t.Errorf("DockerCommand = %v", err)
	}
}
