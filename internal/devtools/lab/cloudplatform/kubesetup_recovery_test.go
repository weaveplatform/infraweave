package cloudplatform

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

func TestUnitWorkerSetupRecoversASecretCreatedBeforeItsUIDWasRecorded(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("cloud workflows use POSIX private file modes")
	}
	const (
		cloud       = "azure"
		endpoint    = "https://cluster.example.test"
		certificate = "-----BEGIN CERTIFICATE-----\nZmFrZQ==\n-----END CERTIFICATE-----\n"
		credential  = "controller-secret-test-fixture"
	)
	ctx := t.Context()
	owner := journal.NewOwner()
	bucket := &fixtureStateBucket{objects: make(map[string]fixtureStateObject)}
	server := httptest.NewServer(bucket)
	t.Cleanup(server.Close)
	store, err := runstate.Open(ctx, testStateSettings(t, t.TempDir(), server.URL))
	if err != nil {
		t.Fatal(err)
	}
	state, err := store.Run(owner)
	if err != nil {
		t.Fatal(err)
	}
	cluster, err := json.Marshal(clusterRecord{Name: "test-workers", Endpoint: endpoint, Certificate: certificate})
	if err != nil {
		t.Fatal(err)
	}
	revision := strings.Repeat("a", 40)
	j := &journal.Deployment{
		Schema: journal.Schema, Kind: journal.KindManagedCloudWorkers, Owner: owner, Revision: revision,
		CleanupSeconds: 60, Clouds: map[string]*journal.Cloud{cloud: {
			Cluster: cluster,
			Stages:  map[string]string{string(Cluster): "applied", string(Deployment): "pending"},
		}},
	}
	if _, err := state.PutJournal(ctx, j, ""); err != nil {
		t.Fatal(err)
	}
	api := &setupRecoveryAPI{
		namespaceUID:       "namespace-original",
		lostCreateResponse: "pool-key",
		secrets: map[string]kube.ObjectMetadata{
			"unrelated": {Name: "unrelated", Namespace: "test-workers", UID: "unrelated-uid", ResourceVersion: "1"},
		},
	}
	api.beforeCreate = func(doc setupDocument) error {
		checkpoint := recordedSetup(ctx, t, state, cloud)
		if checkpoint.NamespaceUID != api.namespaceUID || checkpoint.Status != "applying" ||
			!slices.Contains(checkpoint.Secrets, setupObject{Name: doc.Metadata.Name}) ||
			doc.Metadata.Labels[journal.OwnerLabel] != owner {
			return errors.New("Secret creation started without a durable intent and owner")
		}
		return nil
	}
	original := WorkerStages{State: state, Revision: revision, Directory: t.TempDir(), Runner: &setupRunner{answer: api.answer}}
	controller := filepath.Join(original.Directory, "controller.json")
	if err := os.WriteFile(controller, []byte(`{"id":"operator-test","secret":"`+credential+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	inputs := Inputs{Setup: true, Deployment: Variables{
		"namespace":                  json.RawMessage(`{"name":"test-workers","setup_owned":false}`),
		"pools":                      json.RawMessage(`[{"resource_name":"pool","mode":"Managed","credentials_ref":"pool-key"}]`),
		"management_credentials_ref": json.RawMessage(`{"name":"controller","id_key":"key-id","secret_key":"key-secret"}`),
	}}
	if _, err := original.Setup(ctx, cloud, testClusterCredential{}, inputs, controller, time.Minute); !errors.Is(err, kube.ErrOwnership) {
		t.Fatalf("expected setup to stop after losing the create response: %v", err)
	}
	partial := recordedSetup(ctx, t, state, cloud)
	if partial.Status != "applying" || len(partial.Secrets) != 2 || partial.Secrets[0].UID != "controller-uid" ||
		partial.Secrets[1] != (setupObject{Name: "pool-key"}) || api.secrets["pool-key"].UID == "" {
		t.Fatalf("unexpected interrupted setup checkpoint: %+v", partial)
	}
	raw, err := json.Marshal(partial)
	if err != nil || bytes.Contains(raw, []byte(credential)) {
		t.Fatalf("checkpoint did not keep the credential private: %v", err)
	}

	recovered, err := store.Run(owner)
	if err != nil {
		t.Fatal(err)
	}
	replacement := WorkerStages{State: recovered, Revision: revision, Directory: t.TempDir(), Runner: &setupRunner{answer: api.answer}}
	verifySetupCleanupRejectsInvalidRecords(t, replacement, cloud, partial, raw)
	api.namespaceUID = "namespace-replacement"
	if err := replacement.RemoveSetup(ctx, cloud, testClusterCredential{}); !errors.Is(err, ErrStage) ||
		len(api.deleted) != 0 || recordedSetup(ctx, t, recovered, cloud).Status != "applying" {
		t.Fatalf("cleanup modified a different namespace or retired its recovery record: %v", err)
	}
	api.namespaceUID = "namespace-original"
	if err := replacement.RemoveSetup(ctx, cloud, testClusterCredential{}); err != nil {
		t.Fatal(err)
	}
	if err := replacement.RemoveSetup(ctx, cloud, testClusterCredential{}); err != nil ||
		!slices.Equal(api.deleted, []string{"controller", "pool-key"}) || len(api.secrets) != 1 || api.secrets["unrelated"].UID == "" ||
		recordedSetup(ctx, t, recovered, cloud).Status != "removed" {
		t.Fatalf("replacement runner did not retire exactly the run's setup: %v (%v)", err, api.deleted)
	}
	path := filepath.Join(replacement.Directory, "clouds", cloud, "setup", "kubeconfig")
	config, err := repofiles.Read(t, path)
	if err != nil || !bytes.Contains(config, []byte(endpoint)) ||
		!bytes.Contains(config, []byte(base64.StdEncoding.EncodeToString([]byte(certificate)))) ||
		!bytes.Contains(config, []byte("test-credential")) || bytes.Contains(config, []byte(credential)) {
		t.Fatalf("replacement runner did not reconstruct private cluster access: %v", err)
	}
}

func verifySetupCleanupRejectsInvalidRecords(t *testing.T, stages WorkerStages, cloud string, partial setupRecord, original json.RawMessage) {
	t.Helper()
	var contacted bool
	stages.Runner = &setupRunner{answer: func(command.Spec, []byte) (string, error) {
		contacted = true
		return "", errors.New("unexpected Kubernetes request")
	}}
	for _, tc := range []struct {
		name   string
		change func(*setupRecord)
	}{
		{"applied owned namespace without a UID", func(r *setupRecord) {
			r.Status, r.NamespaceOwned, r.NamespaceUID = "applied", true, ""
			r.Secrets = nil
		}},
		{"applied Secret without a UID", func(r *setupRecord) { r.Status = "applied" }},
		{"invalid Secret name", func(r *setupRecord) { r.Secrets[0].Name = "invalid name" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			contacted = false
			record := partial
			record.Secrets = slices.Clone(partial.Secrets)
			tc.change(&record)
			encoded, err := json.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			if err := stages.State.UpdateCloud(t.Context(), cloud, func(entry *journal.Cloud) error {
				entry.Setup = encoded
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if err := stages.RemoveSetup(t.Context(), cloud, testClusterCredential{}); !errors.Is(err, ErrStage) || contacted {
				t.Fatalf("cleanup accepted an invalid ownership record: %v", err)
			}
		})
	}
	if err := stages.State.UpdateCloud(t.Context(), cloud, func(entry *journal.Cloud) error {
		entry.Setup = original
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func recordedSetup(ctx context.Context, t *testing.T, state runstate.Run, cloud string) setupRecord {
	t.Helper()
	value, _, err := state.LoadJournal(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var record setupRecord
	if err := json.Unmarshal(value.Clouds[cloud].Setup, &record); err != nil {
		t.Fatal(err)
	}
	return record
}

type setupRecoveryAPI struct {
	namespaceUID       string
	lostCreateResponse string
	secrets            map[string]kube.ObjectMetadata
	deleted            []string
	beforeCreate       func(setupDocument) error
}

func (a *setupRecoveryAPI) answer(spec command.Spec, body []byte) (string, error) {
	if spec.Path != "kubectl" || len(spec.Args) < 3 || spec.Args[0] != "--kubeconfig" {
		return "", fmt.Errorf("setup did not use its private kubeconfig: %v", spec.Args)
	}
	args := spec.Args[2:]
	switch {
	case slices.Equal(args, []string{"get", "--raw", "/readyz"}):
		return "ok", nil
	case slices.Equal(args[:min(3, len(args))], []string{"get", "namespace", "test-workers"}):
		return fmt.Sprintf(`[{"name":"test-workers","uid":%q,"resourceVersion":"1","labels":{}}]`, a.namespaceUID), nil
	case len(args) > 3 && args[0] == "get" && args[1] == "secret":
		value, ok := a.secrets[args[2]]
		if !ok {
			return "", nil
		}
		return setupMetadataJSON(value)
	case args[0] == "create":
		return a.create(body)
	case len(args) > 3 && args[0] == "delete" && args[1] == "--raw":
		return "", a.delete(args[2], body)
	default:
		return "", fmt.Errorf("unexpected cleanup request %v", args)
	}
}

func (a *setupRecoveryAPI) create(body []byte) (string, error) {
	var doc setupDocument
	if json.Unmarshal(body, &doc) != nil || doc.Kind != "Secret" || doc.Metadata.Namespace != "test-workers" {
		return "", errors.New("setup did not create a Secret in its delegated namespace")
	}
	if err := a.beforeCreate(doc); err != nil {
		return "", err
	}
	name := doc.Metadata.Name
	created := kube.ObjectMetadata{Name: name, Namespace: doc.Metadata.Namespace, UID: name + "-uid", ResourceVersion: "3", Labels: doc.Metadata.Labels}
	a.secrets[name] = created
	if name == a.lostCreateResponse {
		return "", &command.ExitError{Code: 1}
	}
	return setupMetadataJSON(created)
}

func (a *setupRecoveryAPI) delete(uri string, body []byte) error {
	name, ok := strings.CutPrefix(uri, "/api/v1/namespaces/test-workers/secrets/")
	meta := a.secrets[name]
	var options struct {
		Preconditions map[string]string `json:"preconditions"`
	}
	if !ok || name == "unrelated" || meta.UID == "" || json.Unmarshal(body, &options) != nil ||
		options.Preconditions["uid"] != meta.UID || options.Preconditions["resourceVersion"] != meta.ResourceVersion {
		return errors.New("cleanup requested a non-journaled object or omitted its preconditions")
	}
	delete(a.secrets, name)
	a.deleted = append(a.deleted, name)
	return nil
}

func setupMetadataJSON(value kube.ObjectMetadata) (string, error) {
	raw, err := json.Marshal([]kube.ObjectMetadata{value})
	return string(raw), err //nolint:wrapcheck // the fake kubectl response reports an encoding failure
}
