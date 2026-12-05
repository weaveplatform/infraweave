package cloudplatform

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
)

// ClusterAccess names a cloud's Kubernetes authentication method.
type ClusterAccess interface {
	CheckIdentity(context.Context, map[string]string) error
	ClusterCredential(map[string]string, string) kube.Credential
}

type setupRecord struct {
	Namespace      string        `json:"namespace"`
	NamespaceOwned bool          `json:"namespaceOwned"`
	NamespaceUID   string        `json:"namespaceUid,omitempty"`
	Status         string        `json:"status"`
	Secrets        []setupObject `json:"secrets"`
}

type setupObject struct {
	Name string `json:"name"`
	UID  string `json:"uid,omitempty"`
}

const namespaceObserved = "observed"

// Setup waits for a cluster's authenticated API and records the namespace UID.
// When requested, it also prepares the namespace and Secrets. The returned
// kubeconfig contains only the CA, endpoint and credential command.
func (w WorkerStages) Setup(ctx context.Context, cloud string, provider ClusterAccess, in Inputs, controllerFile string, readiness time.Duration) (string, error) {
	j, _, err := w.State.LoadJournal(ctx)
	if err != nil {
		return "", fmt.Errorf("read Kubernetes setup journal: %w", err)
	}
	k, err := w.kubeClient(ctx, j, cloud, provider)
	if err != nil {
		return "", err
	}
	if len(j.Clouds[cloud].Setup) != 0 {
		return "", fmt.Errorf("%w: Kubernetes setup is already journaled", ErrStage)
	}
	if err := k.WaitAPI(ctx, readiness); err != nil {
		return "", fmt.Errorf("%s cluster readiness: %w", cloud, err)
	}
	checkpoint := func(record setupRecord) error { return w.recordSetup(ctx, cloud, record) }
	if !in.Setup {
		ns, err := readWorkerNamespace(in.Deployment["namespace"])
		if err != nil {
			return "", err
		}
		record := setupRecord{Namespace: ns.Name, NamespaceOwned: *ns.Owned, Status: namespaceObserved}
		if err := ensureNamespace(ctx, k, j.Ownership(), &record, checkpoint); err != nil {
			return "", fmt.Errorf("%s existing worker namespace: %w", cloud, err)
		}
		return k.Kubeconfig, nil
	}
	ns, secrets, err := workerSecrets(in, controllerFile)
	if err != nil {
		return "", err
	}
	if err := applySetup(ctx, k, j.Ownership(), ns, secrets, checkpoint); err != nil {
		return "", fmt.Errorf("%s Kubernetes setup: %w", cloud, err)
	}
	return k.Kubeconfig, nil
}

// RemoveSetup reconstructs the kubeconfig on a fresh runner and removes the
// journaled Kubernetes setup using owner labels and object UIDs.
func (w WorkerStages) RemoveSetup(ctx context.Context, cloud string, provider ClusterAccess) error {
	j, _, err := w.State.LoadJournal(ctx)
	if err != nil {
		return fmt.Errorf("read Kubernetes cleanup journal: %w", err)
	}
	entry := j.Clouds[cloud]
	if entry == nil {
		return fmt.Errorf("%w: Kubernetes cleanup has no cloud record", ErrStage)
	}
	if len(entry.Setup) == 0 {
		return nil
	}
	var record setupRecord
	if jsonv2.Unmarshal(entry.Setup, &record, jsonv2.RejectUnknownMembers(true)) != nil || !validSetup(record) {
		return fmt.Errorf("%w: invalid Kubernetes cleanup record", ErrStage)
	}
	if record.Status == "removed" || record.Status == namespaceObserved {
		return nil
	}
	k, err := w.kubeClient(ctx, j, cloud, provider)
	if err != nil {
		return err
	}
	redactor := w.Redactor
	if redactor == nil {
		redactor = j.Redactor()
	}
	deletion := kube.NamespaceDeletion{
		Where: cloud, Namespace: record.Namespace, Bound: time.Duration(j.CleanupSeconds) * time.Second,
		Progress: w.Progress, Redactor: redactor,
	}
	if err := removeSetup(ctx, k, j.Owner, record, deletion); err != nil {
		diagnosis := kube.Diagnosis{
			Directory: w.Directory, Where: cloud, Phase: "cleanup", Namespace: record.Namespace,
			Redactor: redactor, Progress: w.Progress,
		}
		diagnosticErr := diagnoseSetupCleanup(ctx, k, j.Owner, record, diagnosis)
		return fmt.Errorf("%s Kubernetes cleanup: %w", cloud, errors.Join(err, diagnosticErr))
	}
	record.Status = "removed"
	return w.recordSetup(ctx, cloud, record)
}

func validSetup(record setupRecord) bool {
	if !workerNamespace(record.Namespace) {
		return false
	}
	if record.Status == namespaceObserved {
		return record.NamespaceUID != "" && len(record.Secrets) == 0
	}
	// An interrupted create can leave only its intent. Completed setup records every UID.
	if record.Status != "applying" && record.Status != "applied" && record.Status != "removed" ||
		(!record.NamespaceOwned || record.Status == "applied") && record.NamespaceUID == "" {
		return false
	}
	for _, secret := range record.Secrets {
		if !dnsLabel.MatchString(secret.Name) || record.Status == "applied" && secret.UID == "" {
			return false
		}
	}
	return true
}

func (w WorkerStages) kubeClient(ctx context.Context, j *journal.Deployment, cloud string, provider ClusterAccess) (*kube.Kubectl, error) {
	entry := j.Clouds[cloud]
	if w.Revision == "" || w.Revision != j.Revision || entry == nil || entry.Stages[string(Cluster)] != "applied" || provider == nil {
		return nil, fmt.Errorf("%w: Kubernetes access needs the recorded checkout, a provider and an applied cluster", ErrStage)
	}
	var cluster clusterRecord
	if jsonv2.Unmarshal(entry.Cluster, &cluster, jsonv2.RejectUnknownMembers(true)) != nil || !clusterName.MatchString(cluster.Name) || !httpsOrigin(cluster.Endpoint) {
		return nil, fmt.Errorf("%w: Kubernetes access needs a verified cluster endpoint", ErrStage)
	}
	cert, _ := pem.Decode([]byte(cluster.Certificate))
	if cert == nil || cert.Type != "CERTIFICATE" {
		return nil, fmt.Errorf("%w: Kubernetes access needs the recorded cluster CA", ErrStage)
	}
	if err := provider.CheckIdentity(ctx, entry.Identifiers); err != nil {
		return nil, fmt.Errorf("%s Kubernetes credentials: %w", cloud, err)
	}
	dir := filepath.Join(w.Directory, "clouds", cloud, "setup")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("prepare private kubeconfig directory: %w", err)
	}
	path := filepath.Join(dir, "kubeconfig")
	cred := provider.ClusterCredential(entry.Identifiers, cluster.Name)
	if err := kube.WriteKubeconfig(path, kube.Cluster{Endpoint: cluster.Endpoint, CACertificate: cluster.Certificate}, cred); err != nil {
		return nil, fmt.Errorf("write cloud kubeconfig: %w", err)
	}
	return &kube.Kubectl{Kubeconfig: path, Runner: w.Runner}, nil
}

func (w WorkerStages) recordSetup(ctx context.Context, cloud string, record setupRecord) error {
	raw, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("encode Kubernetes setup record: %w", err)
	}
	if err := w.State.UpdateCloud(ctx, cloud, func(entry *journal.Cloud) error {
		if entry.Stages[string(Cluster)] != "applied" {
			return fmt.Errorf("%w: %s cluster is no longer applied", ErrStage, cloud)
		}
		entry.Setup = raw
		return nil
	}); err != nil {
		return fmt.Errorf("checkpoint Kubernetes setup: %w", err)
	}
	return nil
}

type setupDocument struct {
	APIVersion string            `json:"apiVersion"`
	Kind       string            `json:"kind"`
	Metadata   setupMetadata     `json:"metadata"`
	Type       string            `json:"type,omitempty"`
	Data       map[string][]byte `json:"data,omitempty"`
}

type setupMetadata struct {
	Name      string            `json:"name"`
	Namespace string            `json:"namespace,omitempty"`
	Labels    map[string]string `json:"labels"`
}

func applySetup(ctx context.Context, k *kube.Kubectl, ownership journal.Ownership, ns namespaceInput, secrets []kubeSecret, checkpoint func(setupRecord) error) error {
	record := setupRecord{Namespace: ns.Name, NamespaceOwned: *ns.Owned, Status: "applying", Secrets: []setupObject{}}
	if err := ensureNamespace(ctx, k, ownership, &record, checkpoint); err != nil {
		return err
	}
	for _, secret := range secrets {
		if err := ensureSecret(ctx, k, ownership, secret, &record, checkpoint); err != nil {
			return err
		}
	}
	record.Status = "applied"
	return checkpoint(record)
}

func ensureNamespace(ctx context.Context, k *kube.Kubectl, ownership journal.Ownership, record *setupRecord, checkpoint func(setupRecord) error) error {
	ns := kube.Object{Name: record.Namespace}
	current, err := k.Metadata(ctx, ns)
	if err != nil && !errors.Is(err, kube.ErrObjectMissing) {
		return fmt.Errorf("read setup namespace: %w", err)
	}
	if current != nil {
		if record.NamespaceOwned {
			if err := current.CheckOwner(ownership.Owner, ""); err != nil {
				return fmt.Errorf("verify setup namespace: %w", err)
			}
		}
		record.NamespaceUID = current.UID
		return checkpoint(*record)
	}
	if record.Status == namespaceObserved {
		return fmt.Errorf("%w: the manually prepared namespace is absent", ErrStage)
	}
	if !record.NamespaceOwned {
		return fmt.Errorf("%w: delegated namespace is absent", ErrStage)
	}
	if err := checkpoint(*record); err != nil {
		return err
	}
	created, err := k.Create(ctx, ns, setupDocument{
		APIVersion: "v1", Kind: "Namespace",
		Metadata: setupMetadata{Name: ns.Name, Labels: ownership.Labels},
	})
	if err != nil {
		return fmt.Errorf("create setup namespace: %w", err)
	}
	if err := created.CheckOwner(ownership.Owner, ""); err != nil {
		return fmt.Errorf("verify new setup namespace: %w", err)
	}
	record.NamespaceUID = created.UID
	return checkpoint(*record)
}

func ensureSecret(ctx context.Context, k *kube.Kubectl, ownership journal.Ownership, secret kubeSecret, record *setupRecord, checkpoint func(setupRecord) error) error {
	namespace, err := k.Metadata(ctx, kube.Object{Name: record.Namespace})
	if err != nil {
		return fmt.Errorf("verify the worker Secret's namespace: %w", err)
	}
	if namespace == nil || namespace.UID != record.NamespaceUID {
		return fmt.Errorf("%w: the recorded worker namespace has changed", ErrStage)
	}
	if record.NamespaceOwned {
		if err := namespace.CheckOwner(ownership.Owner, record.NamespaceUID); err != nil {
			return fmt.Errorf("verify the worker Secret's namespace owner: %w", err)
		}
	}
	obj := kube.Object{Namespace: record.Namespace, Name: secret.Name}
	current, err := k.Metadata(ctx, obj)
	if err != nil && !errors.Is(err, kube.ErrObjectMissing) {
		return fmt.Errorf("read worker Secret metadata: %w", err)
	}
	if current != nil {
		return fmt.Errorf("%w: a worker Secret name is already in use", ErrStage)
	}
	record.Secrets = append(record.Secrets, setupObject{Name: secret.Name})
	if err := checkpoint(*record); err != nil {
		return err
	}
	created, err := k.Create(ctx, obj, setupDocument{
		APIVersion: "v1", Kind: "Secret", Type: "Opaque", Data: secret.Data,
		Metadata: setupMetadata{Name: obj.Name, Namespace: obj.Namespace, Labels: ownership.Labels},
	})
	if err != nil {
		return fmt.Errorf("create worker Secret: %w", err)
	}
	if err := created.CheckOwner(ownership.Owner, ""); err != nil {
		return fmt.Errorf("verify worker Secret: %w", err)
	}
	record.Secrets[len(record.Secrets)-1].UID = created.UID
	return checkpoint(*record)
}

func removeSetup(ctx context.Context, k *kube.Kubectl, owner string, record setupRecord, deletion kube.NamespaceDeletion) error {
	if record.NamespaceOwned {
		if err := k.DeleteOwnedNamespace(ctx, deletion, owner, record.NamespaceUID); err != nil {
			return fmt.Errorf("delete run namespace: %w", err)
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, deletion.Bound)
	defer cancel()
	ns := kube.Object{Name: record.Namespace}
	current, err := k.Metadata(ctx, ns)
	if errors.Is(err, kube.ErrObjectMissing) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read delegated namespace: %w", err)
	}
	if current.UID != record.NamespaceUID {
		return fmt.Errorf("%w: the delegated namespace has been replaced", ErrStage)
	}
	for _, secret := range record.Secrets {
		if err := k.DeleteOwned(ctx, kube.Object{Namespace: record.Namespace, Name: secret.Name}, owner, secret.UID, deletion.Bound); err != nil {
			return fmt.Errorf("remove worker Secret: %w", err)
		}
	}
	return nil
}

func diagnoseSetupCleanup(ctx context.Context, k *kube.Kubectl, owner string, record setupRecord, diagnosis kube.Diagnosis) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	current, err := k.Metadata(ctx, kube.Object{Name: record.Namespace})
	if err != nil {
		return nil //nolint:nilerr // only read workload diagnostics from the recorded namespace
	}
	if record.NamespaceUID != "" && current.UID != record.NamespaceUID ||
		record.NamespaceOwned && current.CheckOwner(owner, record.NamespaceUID) != nil {
		return nil
	}
	_, err = k.Diagnose(ctx, diagnosis)
	return err //nolint:wrapcheck // Diagnose names the diagnostics
}
