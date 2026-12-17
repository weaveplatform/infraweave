package localk3scluster

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// KubeconfigFile is the kubeconfig the services root names in the run's
// PKI directory, which the readiness writes and the gherkin feature scenarios
// read.
const KubeconfigFile = "kubernetes.json"

// DiagnosticsPhase names the evidence file Diagnostics writes:
// evidence/local-k3s-cluster-kubernetes-failure.log.
const DiagnosticsPhase = "failure"

// New returns the local-k3s-cluster infrastructure of s for the repository at repo:
// the local-docker-services infrastructure with the k3s cluster beside its services.
func New(s localdockerservices.Settings, repo string) *localdockerservices.Provisioner {
	p := localdockerservices.New(s, repo)
	p.Cluster = &Cluster{Services: p}
	return p
}

// Cluster is the k3s cluster the services root applies for a local-k3s-cluster
// run.
type Cluster struct {
	// Services is the platform the cluster belongs to; its Docker and
	// Runner reach the cluster's container.
	Services *localdockerservices.Provisioner
	// Kubectl is the kubectl Diagnostics runs; empty is kubectl on PATH.
	Kubectl string
	// Bound and Interval bound the readiness wait; zero is kube's.
	Bound, Interval time.Duration
}

var _ localdockerservices.Cluster = (*Cluster)(nil)

// Ready waits for the cluster of the services s: its container carries
// the run's owner labels, and the kubeconfig it exports reaches a ready
// API with one Ready node and the namespace annotated with the owner. It
// then writes the kubeconfig the gherkin feature scenarios read.
func (c *Cluster) Ready(ctx context.Context, r testinfrastructure.Run, s localdockerservices.Services) error {
	if s.Kubernetes == nil {
		return fmt.Errorf("%w: no kubernetes section", localdockerservices.ErrOutput)
	}
	return c.Wait(ctx, r.Directory, s.Owner, s.CapabilityProfile, *s.Kubernetes)
}

// Wait waits for the cluster k of the run in directory, which owner and
// capability profile label, as Ready does.
func (c *Cluster) Wait(ctx context.Context, directory, owner, profile string, k deployment.Kubernetes) error {
	w := kube.Readiness{
		Owner: owner, Suite: profile, Directory: directory,
		Cluster: kube.Local{Container: k.Container, Endpoint: k.Endpoint, Namespace: k.Namespace, Kubeconfig: k.Kubeconfig},
		Docker:  c.Services.Docker, Runner: c.Services.Runner, Bound: c.Bound, Interval: c.Interval,
	}
	if err := w.Wait(ctx); err != nil {
		return err //nolint:wrapcheck // Wait names the check that failed
	}
	return nil
}

// Diagnostics reads the cluster through the run's kubeconfig after a
// failure: the full file goes to the evidence and a summary group to the
// job log. A run whose cluster never became ready has no kubeconfig and
// keeps nothing; a kubectl that cannot answer is recorded in the file.
func (c *Cluster) Diagnostics(ctx context.Context, r testinfrastructure.Run) error {
	j, err := journal.Read(r.Directory)
	if err != nil {
		return fmt.Errorf("kubernetes diagnostics: %w", err)
	}
	k := kube.Kubectl{
		Kubeconfig: filepath.Join(r.Directory, localdockerservices.PKIDirectory, KubeconfigFile),
		Path:       c.Kubectl, Runner: c.Services.Runner,
	}
	_, err = k.Diagnose(ctx, kube.Diagnosis{
		Directory: r.Directory, Where: string(c.Services.Name()), Phase: DiagnosticsPhase,
		Namespace: deployment.KubernetesNamespace(j.Owner), Redactor: &evidence.Redactor{}, Progress: r.Progress,
	})
	return err //nolint:wrapcheck // Diagnose names the diagnostics
}
