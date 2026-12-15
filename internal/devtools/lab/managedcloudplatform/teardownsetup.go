package managedcloudplatform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
)

// secretGrace is how much longer than its own --timeout a Secret's
// deletion may take before kubectl counts as unavailable.
const secretGrace = 30 * time.Second

// removeSetup removes what setup created in cloud's cluster, after the
// pool deployment and before the cluster: a namespace setup owns goes
// whole, waiting for it to leave Terminating and naming what holds it,
// and a delegated one loses only the Secrets setup created. Each removal
// is read back; an unreachable cluster or an object that remains fails
// it. The journal then records the setup as removed, and a removed or
// abandoned setup is not removed again.
func (t *teardown) removeSetup(ctx context.Context, cloud string) error {
	cc := t.cleanup(cloud)
	raw := t.d.Clouds[cloud].Setup
	if len(raw) == 0 {
		t.mu.Lock()
		cc.Setup = &SetupCleanup{State: "none"}
		t.mu.Unlock()
		return nil
	}
	var record SetupRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return fmt.Errorf("%w: the journal's setup record: %w", ErrWorkers, err)
	}
	done := &SetupCleanup{State: record.Status, Namespace: record.Namespace, NamespaceOwned: record.NamespaceOwned, Secrets: len(record.Secrets)}
	if record.Status == SetupRemoved || record.Status == SetupAbandonedWithCluster {
		t.mu.Lock()
		cc.Setup = done
		t.mu.Unlock()
		return nil
	}
	k, err := t.kubectl(ctx, cloud)
	if err != nil {
		return err
	}
	if record.NamespaceOwned {
		bound, err := t.remaining()
		if err != nil {
			return err
		}
		t.line(cloud, "setup: deleting namespace "+record.Namespace)
		if err := k.DeleteNamespace(ctx, kube.NamespaceDeletion{
			Where: cloud, Namespace: record.Namespace, Bound: bound, Progress: t.r.Progress,
		}); err != nil {
			return fmt.Errorf("%w: setup: %w", ErrWorkers, err)
		}
	} else {
		for _, name := range record.Secrets {
			if err := t.deleteSecret(ctx, k, cloud, record.Namespace, name); err != nil {
				return err
			}
		}
	}
	if err := t.recordSetupStatus(cloud, SetupRemoved); err != nil {
		return err
	}
	done.State = SetupRemoved
	t.mu.Lock()
	cc.Setup = done
	t.mu.Unlock()
	return nil
}

// deleteSecret deletes one Secret setup created in a delegated namespace,
// waiting for it within the time left, and reads it back as gone.
func (t *teardown) deleteSecret(ctx context.Context, k *kube.Kubectl, cloud, namespace, name string) error {
	bound, err := t.remaining()
	if err != nil {
		return err
	}
	t.line(cloud, "setup: deleting Secret "+name)
	out, err := k.RunWithin(ctx, bound+secretGrace, "delete", "secret", name, "--namespace", namespace,
		"--ignore-not-found", "--wait=true", "--timeout="+strconv.Itoa(int(bound.Seconds()))+"s")
	if err != nil {
		return fmt.Errorf("%w: setup: %w", ErrWorkers, err)
	}
	if out.Failed() {
		return fmt.Errorf("%w: setup: %s Secret %s could not be deleted", ErrWorkers, cloud, name)
	}
	found, err := k.Run(ctx, "get", "secret", name, "--namespace", namespace, "--ignore-not-found", "-o", "name")
	if err != nil {
		return fmt.Errorf("%w: setup: %w", ErrWorkers, err)
	}
	if found.Failed() || strings.TrimSpace(found.Stdout) != "" {
		return fmt.Errorf("%w: setup: %s Secret %s is not verified absent", ErrWorkers, cloud, name)
	}
	return nil
}

// recordSetupStatus writes status into cloud's setup record.
func (t *teardown) recordSetupStatus(cloud, status string) error {
	var record SetupRecord
	if err := json.Unmarshal(t.d.Clouds[cloud].Setup, &record); err != nil {
		return fmt.Errorf("%w: the journal's setup record: %w", ErrWorkers, err)
	}
	record.Status = status
	return recordSetup(t.j, cloud, record)
}

// kubectl reaches cloud's cluster through the kubeconfig the run wrote,
// or, in a directory a fresh process rebuilt, through one written from
// the cluster stage's output and the provider's credential plugin, once
// the stage's owner is verified.
func (t *teardown) kubectl(ctx context.Context, cloud string) (*kube.Kubectl, error) {
	pr, err := t.p.providers().Lookup(cloud)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrWorkers, err)
	}
	path := filepath.Join(t.r.Directory, cloud, KubeconfigFile)
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		if err := t.writeKubeconfig(ctx, pr, cloud, path); err != nil {
			return nil, err
		}
	}
	return &kube.Kubectl{Kubeconfig: path, Runner: t.p.kubeRunner(), Env: pr.Environment(t.p.environ())}, nil
}

func (t *teardown) writeKubeconfig(ctx context.Context, pr provider.Provider, cloud, path string) error {
	clusterStage, _, err := t.p.workerStages(t.d.HostingEnvironment, cloud)
	if err != nil {
		return err
	}
	if err := t.e.Check(ctx, clusterStage); err != nil {
		return fmt.Errorf("%w: %w", ErrWorkers, err)
	}
	raw, err := t.e.Output(ctx, clusterStage, "cluster")
	if err != nil {
		return fmt.Errorf("%w: %w", ErrWorkers, err)
	}
	var c clusterOutput
	if err := json.Unmarshal(raw, &c); err != nil || c.Endpoint == "" || c.CACertificate == "" || c.Name == "" {
		return fmt.Errorf("%w: the %s cluster output names no endpoint, CA and name to reach the setup through", ErrWorkers, cloud)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("%w: %w", ErrWorkers, err)
	}
	ids := provider.Identifiers(t.d.Clouds[cloud].Identifiers)
	if err := kube.WriteKubeconfig(path, kube.Cluster{Endpoint: c.Endpoint, CACertificate: c.CACertificate}, pr.ClusterCredential(ids, c.Name)); err != nil {
		return fmt.Errorf("%w: %w", ErrWorkers, err)
	}
	return nil
}
