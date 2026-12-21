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
		removed, err := t.forceHeldPools(ctx, k, cloud, record.Namespace)
		if err != nil {
			return fmt.Errorf("%w: setup: %w", ErrWorkers, err)
		}
		done.FinalizersRemoved = removed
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

// poolReleaseBound bounds how long the WorkerPools of a namespace the
// setup owns may take to be released by their controller. It covers the
// chart's uninstall wait of 600 seconds, within which the controller's
// cleanup_timeout of 120 seconds is retried.
const poolReleaseBound = 10 * time.Minute

// ownedNamespace is the namespace cloud's setup created and has not yet
// removed or abandoned, or "" when there is none.
func (t *teardown) ownedNamespace(cloud string) (string, error) {
	t.mu.Lock()
	stopped := t.stopped[cloud]
	t.mu.Unlock()
	if t.d.Clouds[cloud] == nil || stopped || len(t.d.Clouds[cloud].Setup) == 0 {
		return "", nil
	}
	var record SetupRecord
	if err := json.Unmarshal(t.d.Clouds[cloud].Setup, &record); err != nil {
		return "", fmt.Errorf("%w: the journal's setup record: %w", ErrWorkers, err)
	}
	if !record.NamespaceOwned || record.Status == SetupRemoved || record.Status == SetupAbandonedWithCluster {
		return "", nil
	}
	return record.Namespace, nil
}

// releasePools deletes the WorkerPools of the namespace cloud's setup
// owns, once its pool deployment is destroyed and before the hosting
// deployment's destroy, and waits within poolReleaseBound for their
// controller to release them. A pool deployment whose apply failed can
// leave its Helm release unrecorded, so its destroy runs no uninstall and
// no pre-delete hook; deleting the pools here does that hook's work, and
// the namespace's deletion removes the release's objects and storage
// Secrets, all of which the chart puts in that namespace. Deleting the
// namespace with its pools in place would end the controller with them,
// leaving their finalizers to no one. Pools still held are left to
// removeSetup. A release that cannot run, such as through an unreachable
// cluster, is reported and fails nothing here: removeSetup meets the same
// cluster, and fails or abandons the setup as its options say.
func (t *teardown) releasePools(ctx context.Context, cloud string) error {
	namespace, err := t.ownedNamespace(cloud)
	if err == nil && namespace != "" {
		err = t.releaseNamespacePools(ctx, cloud, namespace)
	}
	if err != nil {
		t.line(cloud, "setup: WorkerPools not released: "+t.e.Redactor.Scrub(err.Error()))
	}
	return nil
}

func (t *teardown) releaseNamespacePools(ctx context.Context, cloud, namespace string) error {
	k, err := t.kubectl(ctx, cloud)
	if err != nil {
		return err
	}
	releases, err := k.HelmReleases(ctx, namespace)
	if err != nil {
		return fmt.Errorf("%w: setup: %w", ErrWorkers, err)
	}
	for _, name := range releases {
		t.line(cloud, "setup: Helm release "+name+" is left in namespace "+namespace+
			" by the pool deployment's destroy; its WorkerPools are released, and its namespace deletion removes the rest")
	}
	bound, err := t.remaining()
	if err != nil {
		return err
	}
	if _, err := k.ReleasePools(ctx, kube.PoolRelease{
		Where: cloud, Namespace: namespace, Bound: min(bound, poolReleaseBound), Progress: t.r.Progress,
	}); err != nil {
		return fmt.Errorf("%w: setup: %w", ErrWorkers, err)
	}
	return nil
}

// forceHeldPools removes the cleanup finalizer of the WorkerPools still in
// namespace, and names them, once the hosting deployment, the only
// installation they can be registered with, is destroyed: nothing remote
// is left for their controller to delete. While it is not destroyed the
// finalizers stay, and the namespace deletion names them as its blockers.
func (t *teardown) forceHeldPools(ctx context.Context, k *kube.Kubectl, cloud, namespace string) ([]string, error) {
	pools, err := k.WorkerPools(ctx, namespace)
	if err != nil {
		return nil, fmt.Errorf("read the WorkerPools: %w", err)
	}
	if len(pools) == 0 {
		return nil, nil
	}
	names := make([]string, 0, len(pools))
	for _, p := range pools {
		names = append(names, p.Name)
	}
	listed := strings.Join(names, ", ")
	t.mu.Lock()
	done := t.hostingDone
	t.mu.Unlock()
	if done != nil {
		t.line(cloud, "setup: WorkerPools "+listed+" wait for the hosting deployment's destroy")
		select {
		case <-done:
		case <-ctx.Done():
			return nil, fmt.Errorf("wait for the hosting deployment's destroy: %w", context.Cause(ctx))
		}
	}
	t.mu.Lock()
	destroyed := done != nil && t.hostingDestroyed
	t.mu.Unlock()
	if !destroyed {
		t.line(cloud, "setup: WorkerPools "+listed+" keep their "+kube.CleanupFinalizer+" finalizer: the hosting deployment is not destroyed")
		return nil, nil
	}
	for _, name := range names {
		if err := k.RemoveCleanupFinalizer(ctx, namespace, name); err != nil {
			return nil, err //nolint:wrapcheck // kube names the pool and the finalizer
		}
	}
	t.line(cloud, "setup: removed the "+kube.CleanupFinalizer+" finalizer of WorkerPools "+listed+": the hosting deployment is destroyed")
	return names, nil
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
