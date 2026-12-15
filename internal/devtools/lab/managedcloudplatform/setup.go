package managedcloudplatform

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/inputs"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/stages"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/onboard"
)

// The statuses of a setup in the journal. Creating is written before the
// first object is applied and stays after a failure, so a teardown
// removes a half-made setup.
const (
	SetupCreating = "creating"
	SetupCreated  = "created"
)

// SetupRecord is a cloud's setup in the journal: the namespace, whether
// setup owns it, and the name of every Secret it creates. It holds no
// Secret value.
type SetupRecord struct {
	Namespace      string   `json:"namespace"`
	NamespaceOwned bool     `json:"namespaceOwned"`
	Secrets        []string `json:"secrets"`
	Status         string   `json:"status"`
}

// secret is one Secret setup creates: its name and its data, which reach
// kubectl on standard input alone.
type secret struct {
	name string
	data map[string][]byte
}

// managementRef is the deployment's management_credentials_ref variable.
type managementRef struct {
	Name      string `json:"name"`
	IDKey     string `json:"id_key"`     //nolint:tagliatelle // the root's variable
	SecretKey string `json:"secret_key"` //nolint:tagliatelle // the root's variable
}

// setupPool is the part of a pool the setup reads.
type setupPool struct {
	ResourceName   string `json:"resource_name"` //nolint:tagliatelle // the root's variable
	Mode           string `json:"mode"`
	CredentialsRef string `json:"credentials_ref"` //nolint:tagliatelle // the root's variable
}

// setup creates what the worker pool deployment names in the cluster:
// the namespace, owned by setup unless the inputs delegate it, labelled
// with the run's ownership labels; the management Secret holding the
// onboarded worker-pool controller key; and one Secret per pool, holding
// a Managed pool's P-256 private key generated in process, or an Existing
// or Public pool's credentials from its private file. The journal records
// the setup, creating, before the first object is applied, and created
// once the last is.
func (p *Platform) setup(ctx context.Context, e *stages.Engine, cloud string, in inputs.Cloud, k *kube.Kubectl) error {
	namespace := in.Setup.Namespace
	var ns struct {
		SetupOwned bool `json:"setup_owned"` //nolint:tagliatelle // the root's variable
	}
	// Parse holds deployment.namespace to an object with setup_owned
	// whenever the inputs ask for a setup.
	_ = json.Unmarshal(in.Deployment["namespace"], &ns)
	secrets, err := setupSecrets(e.Directory, in)
	if err != nil {
		return err
	}
	record := SetupRecord{Namespace: namespace, NamespaceOwned: ns.SetupOwned, Secrets: make([]string, 0, len(secrets)), Status: SetupCreating}
	for _, s := range secrets {
		record.Secrets = append(record.Secrets, s.name)
	}
	if err := recordSetup(e.Journal, cloud, record); err != nil {
		return err
	}
	labels := e.Journal.Ownership().Labels
	metadata := func(name string, namespaced bool) map[string]any {
		m := map[string]any{"name": name, "labels": labels}
		if namespaced {
			m["namespace"] = namespace
		}
		return m
	}
	if ns.SetupOwned {
		doc := map[string]any{"apiVersion": "v1", "kind": "Namespace", "metadata": metadata(namespace, false)}
		if err := k.Apply(ctx, doc, "namespace "+namespace); err != nil {
			return fmt.Errorf("%w: setup: %w", ErrWorkers, err)
		}
	} else {
		out, err := k.Run(ctx, "get", "namespace", namespace, "-o", "name")
		if err != nil {
			return fmt.Errorf("%w: setup: %w", ErrWorkers, err)
		}
		if out.Failed() {
			return fmt.Errorf("%w: setup: the delegated namespace %s is not readable", ErrWorkers, namespace)
		}
	}
	for _, s := range secrets {
		doc := map[string]any{"apiVersion": "v1", "kind": "Secret", "type": "Opaque", "metadata": metadata(s.name, true), "data": s.data}
		if err := k.Apply(ctx, doc, "Secret "+s.name); err != nil {
			return fmt.Errorf("%w: setup: %w", ErrWorkers, err)
		}
	}
	record.Status = SetupCreated
	return recordSetup(e.Journal, cloud, record)
}

func recordSetup(j *journal.Journal, cloud string, record SetupRecord) error {
	raw, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("%w: setup journal: %w", ErrWorkers, err)
	}
	if err := j.Record(cloud, func(c *journal.Cloud) { c.Setup = raw }); err != nil {
		return fmt.Errorf("%w: setup journal: %w", ErrWorkers, err)
	}
	return nil
}

// setupSecrets are the Secrets setup creates, in order: the management
// Secret, when the deployment names one, then each pool's.
func setupSecrets(directory string, in inputs.Cloud) ([]secret, error) {
	var out []secret
	if raw, ok := in.Deployment["management_credentials_ref"]; ok && string(raw) != "null" {
		var ref managementRef
		if err := json.Unmarshal(raw, &ref); err != nil || ref.Name == "" || ref.IDKey == "" || ref.SecretKey == "" {
			return nil, fmt.Errorf("%w: setup: deployment.management_credentials_ref needs name, id_key and secret_key", ErrWorkers)
		}
		key, err := controllerKey(filepath.Join(directory, OnboardingDirectory))
		if err != nil {
			return nil, err
		}
		out = append(out, secret{name: ref.Name, data: map[string][]byte{ref.IDKey: []byte(key.ID), ref.SecretKey: []byte(key.Secret)}})
	}
	var pools []setupPool
	if err := json.Unmarshal(in.Deployment["pools"], &pools); err != nil {
		return nil, fmt.Errorf("%w: setup: deployment.pools is not a list of pools", ErrWorkers)
	}
	var files map[string]map[string]string
	if len(in.Setup.PoolCredentials) > 0 {
		var err error
		if files, err = inputs.ReadSetup(in.Setup); err != nil {
			return nil, fmt.Errorf("%w: setup: %w", ErrWorkers, err)
		}
	}
	for _, pool := range pools {
		if pool.Mode == inputs.PoolManaged {
			key, err := poolKey()
			if err != nil {
				return nil, err
			}
			out = append(out, secret{name: pool.CredentialsRef, data: map[string][]byte{"privateKey": key}})
			continue
		}
		creds := files[pool.ResourceName]
		if !slices.Equal(slices.Sorted(maps.Keys(creds)), []string{"privateKey", "token"}) {
			return nil, fmt.Errorf("%w: setup: the credentials of pool %s must hold exactly token and privateKey", ErrWorkers, pool.ResourceName)
		}
		out = append(out, secret{name: pool.CredentialsRef, data: map[string][]byte{
			"token": []byte(creds["token"]), "privateKey": []byte(creds["privateKey"]),
		}})
	}
	return out, nil
}

// apiKey is a key file onboarding writes.
type apiKey struct {
	ID     string `json:"id"`
	Secret string `json:"secret"`
}

// controllerKey reads the worker-pool controller key onboarding wrote in
// directory: exactly an id and a secret.
func controllerKey(directory string) (apiKey, error) {
	path := onboard.KeyFile(directory, onboard.WorkerPoolController)
	raw, err := os.ReadFile(path) //nolint:gosec // the run's own onboarding directory
	if err != nil {
		return apiKey{}, fmt.Errorf("%w: setup: the onboarded %s key is unreadable", ErrWorkers, onboard.WorkerPoolController)
	}
	var key apiKey
	if err := strict(raw, &key, "the onboarded "+onboard.WorkerPoolController+" key"); err != nil || key.ID == "" || key.Secret == "" {
		return apiKey{}, fmt.Errorf("%w: setup: the onboarded %s key must hold exactly an id and a secret", ErrWorkers, onboard.WorkerPoolController)
	}
	return key, nil
}

// poolKey is a new P-256 private key in PKCS#8 PEM, generated in process:
// it exists only in memory and in the pool's Secret.
func poolKey() ([]byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("%w: setup: a pool key could not be generated: %w", ErrWorkers, err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("%w: setup: a pool key could not be encoded: %w", ErrWorkers, err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}
