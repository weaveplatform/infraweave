package localk3scluster_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localk3scluster"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

func kubernetesSuite(t *testing.T) capabilityprofile.Definition {
	t.Helper()
	c, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	s, err := c.ByID("local-machine/kubernetes-worker-execution")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func newRun(t *testing.T) (testinfrastructure.Run, *bytes.Buffer) {
	t.Helper()
	var progress bytes.Buffer
	return testinfrastructure.Run{
		Suite: kubernetesSuite(t), Platform: capabilityprofile.InfrastructureLocalK3sCluster, Directory: t.TempDir(),
		Owner: journal.NewOwner(), Progress: evidence.NewProgress(&progress, &evidence.Redactor{}),
	}, &progress
}

// ownerOnly skips where no file is owner-only: the manifest is refused
// there.
func ownerOnly(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows reports no owner-only mode, so no manifest is read there")
	}
}

func TestUnitAKubernetesRunDeploysTheServicesAndTheCluster(t *testing.T) {
	ownerOnly(t)
	h := newHost(t)
	p, _ := h.platform(t)
	r, _ := newRun(t)
	if pre, err := p.Preflight(t.Context(), r); err != nil || pre.TerraformVersion != deps.Terraform.Version {
		t.Fatalf("Preflight = %+v, %v", pre, err)
	}
	j, err := p.Up(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	d, err := p.Attach(t.Context(), r, j)
	if err != nil {
		t.Fatal(err)
	}
	if d.DeployedOn != capabilityprofile.InfrastructureLocalK3sCluster || d.Kubernetes == nil ||
		d.Kubernetes.Kubeconfig != filepath.Join(r.Directory, "pki", localk3scluster.KubeconfigFile) {
		t.Fatalf("manifest %+v", d)
	}
	for _, file := range []string{d.Kubernetes.Kubeconfig, filepath.Join(r.Directory, "pki", "kubernetes-key.pem")} {
		if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", file, info, err)
		}
	}
	if err := deployment.Write(filepath.Join(r.Directory, acceptancerun.ManifestFile), &d); err != nil {
		t.Fatal(err)
	}
	v, err := p.Verify(t.Context(), testinfrastructure.Run{Directory: r.Directory})
	if err != nil || len(v.Controls) != 5 || v.Controls[4].Name != localdockerservices.ControlCluster || !v.Passed {
		t.Fatalf("Verify = %+v, %v", v, err)
	}
	c, err := p.Down(t.Context(), r)
	if err != nil || !c.Passed || !c.PrivateInputsRemoved {
		t.Fatalf("Down = %+v, %v", c, err)
	}
	if _, err := os.Stat(d.Kubernetes.Kubeconfig); !errors.Is(err, os.ErrNotExist) || h.labelled() {
		t.Errorf("after Down the kubeconfig is %v and a container is labelled: %t", err, h.labelled())
	}
}

func TestUnitAClusterThatFailsReadinessFailsTheRunNamingTheCheck(t *testing.T) {
	h := newHost(t)
	h.notReady = true
	p, c := h.platform(t)
	c.Bound = 50 * time.Millisecond
	r, _ := newRun(t)
	j, err := p.Up(t.Context(), r)
	if !errors.Is(err, kube.ErrNotReady) || !strings.Contains(err.Error(), "the last check failed: kubernetes probe: Kubernetes node is not Ready") || j.Owner != r.Owner {
		t.Fatalf("Up = %+v, %v", j, err)
	}
	if _, err := os.Stat(filepath.Join(r.Directory, localdockerservices.ReadinessFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("readiness.json: %v", err)
	}
	if cleanup, err := p.Down(t.Context(), r); err != nil || !cleanup.Passed {
		t.Errorf("Down = %+v, %v", cleanup, err)
	}
}

func TestUnitReadyRefusesServicesWithoutACluster(t *testing.T) {
	h := newHost(t)
	_, c := h.platform(t)
	r, _ := newRun(t)
	if err := c.Ready(t.Context(), r, localdockerservices.Services{}); !errors.Is(err, localdockerservices.ErrOutput) {
		t.Errorf("Ready = %v", err)
	}
}

func TestUnitDiagnosticsReadTheClusterThroughTheRunsKubeconfig(t *testing.T) {
	h := newHost(t)
	p, _ := h.platform(t)
	r, progress := newRun(t)
	if _, err := p.Up(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	if err := p.Diagnostics(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	raw, err := repofiles.Read(t, filepath.Join(r.Directory, evidence.Directory, "local-k3s-cluster-kubernetes-"+localk3scluster.DiagnosticsPhase+".log"))
	if err != nil {
		t.Fatal(err)
	}
	namespace := deployment.KubernetesNamespace(r.Owner)
	if !strings.Contains(string(raw), "kubectl --kubeconfig "+filepath.Join(r.Directory, "pki", localk3scluster.KubeconfigFile)) ||
		!strings.Contains(string(raw), namespace) || !strings.Contains(progress.String(), "namespace "+namespace) {
		t.Errorf("evidence:\n%s\nprogress:\n%s", raw, progress)
	}
}

func TestUnitDiagnosticsOfAClusterNeverReachedKeepNothing(t *testing.T) {
	h := newHost(t)
	p, _ := h.platform(t)
	r, _ := newRun(t)
	if err := p.Diagnostics(t.Context(), r); err == nil {
		t.Error("Diagnostics without a journal passed")
	}
	if err := journal.Write(
		r.Directory,
		&journal.Deployment{Schema: journal.Schema, Owner: r.Owner, HostingEnvironment: "local-machine", CapabilityProfile: "local-machine/kubernetes-worker-execution"},
	); err != nil {
		t.Fatal(err)
	}
	if err := p.Diagnostics(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(r.Directory, evidence.Directory)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("evidence: %v", err)
	}
}
