package cloudplatform

import (
	"crypto/elliptic"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

func TestUnitWorkerSecretsUseTheOnboardedKeyAndGenerateP256InMemory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("cloud workflows use POSIX private file modes")
	}
	t.Parallel()
	const controller = `{"id":"controller-id","secret":"controller-secret"}`
	path := filepath.Join(t.TempDir(), "controller.json")
	if err := os.WriteFile(path, []byte(controller), 0o600); err != nil {
		t.Fatal(err)
	}
	in := Inputs{Deployment: Variables{
		"namespace":                  json.RawMessage(`{"name":"lab-workers","setup_owned":true}`),
		"pools":                      json.RawMessage(`[{"resource_name":"pool","mode":"Managed","credentials_ref":"pool-secret"}]`),
		"management_credentials_ref": json.RawMessage(`{"name":"controller","id_key":"key-id","secret_key":"key-secret"}`),
	}}
	ns, secrets, err := workerSecrets(in, path)
	if err != nil || ns.Name != "lab-workers" || len(secrets) != 2 || string(secrets[0].Data["key-secret"]) != "controller-secret" ||
		string(secrets[0].Data["key-id"]) != "controller-id" {
		t.Fatalf("could not prepare worker Secret inputs: %v", err)
	}
	block, _ := pem.Decode(secrets[1].Data["privateKey"])
	if block == nil || block.Type != "EC PRIVATE KEY" {
		t.Fatal("worker private key is not an EC key")
	}
	key, err := x509.ParseECPrivateKey(block.Bytes)
	if err != nil || key.Curve != elliptic.P256() {
		t.Fatalf("worker private key is not P-256: %v", err)
	}
	in.Deployment["pools"] = json.RawMessage(`[{"resource_name":"pool","mode":"Managed","credentials_ref":"controller"}]`)
	if _, _, err := workerSecrets(in, path); !errors.Is(err, ErrInputs) {
		t.Fatalf("accepted two credentials for the same Secret: %v", err)
	}
}

func TestUnitSetupJournalsIntentWithoutSecretValuesBeforeMutation(t *testing.T) {
	t.Parallel()
	owner := journal.NewOwner()
	ownership := (&journal.Deployment{Owner: owner, Suite: "workers-fixture"}).Ownership()
	secret := "secret-fixture"
	var records []string
	var createdNS bool
	fixture := &setupRunner{answer: func(spec command.Spec, data []byte) (string, error) {
		args := strings.Join(spec.Args[2:], " ")
		switch {
		case strings.HasPrefix(args, "get namespace lab-workers "):
			if !createdNS {
				return "", nil
			}
			return fmt.Sprintf(`[{"name":"lab-workers","uid":"ns","resourceVersion":"1","labels":{%q:%q}}]`, journal.OwnerLabel, owner), nil
		case strings.HasPrefix(args, "get secret worker "):
			return "", nil
		case strings.HasPrefix(args, "create ") && strings.Contains(string(data), `"kind":"Namespace"`):
			if len(records) != 1 || !strings.Contains(records[0], `"status":"applying"`) {
				t.Fatal("namespace creation was not journaled in advance")
			}
			createdNS = true
			return fmt.Sprintf(`[{"name":"lab-workers","uid":"ns","resourceVersion":"1","labels":{%q:%q}}]`, journal.OwnerLabel, owner), nil
		case strings.HasPrefix(args, "create ") && strings.Contains(string(data), `"kind":"Secret"`):
			if len(records) != 3 || !strings.Contains(records[2], `"name":"worker"`) ||
				!strings.Contains(string(data), base64.StdEncoding.EncodeToString([]byte(secret))) || strings.Contains(args, secret) {
				t.Fatal("Secret creation did not keep the intent durable and the value private")
			}
			return fmt.Sprintf(`[{"name":"worker","namespace":"lab-workers","uid":"secret","resourceVersion":"2","labels":{%q:%q}}]`, journal.OwnerLabel, owner), nil
		default:
			t.Fatalf("unexpected Kubernetes setup command %q", args)
			return "", errors.New("unexpected request")
		}
	}}
	owned := true
	k := &kube.Kubectl{Runner: fixture}
	err := applySetup(t.Context(), k, ownership, namespaceInput{Name: "lab-workers", Owned: &owned},
		[]kubeSecret{{Name: "worker", Data: map[string][]byte{"privateKey": []byte(secret)}}}, func(record setupRecord) error {
			raw, err := json.Marshal(record)
			if strings.Contains(string(raw), secret) || strings.Contains(string(raw), base64.StdEncoding.EncodeToString([]byte(secret))) {
				t.Fatal("a Secret value reached the recovery journal")
			}
			records = append(records, string(raw))
			return err
		})
	if err != nil || len(records) != 5 || !strings.Contains(records[4], `"status":"applied"`) {
		t.Fatalf("setup completed with %d checkpoints: %v", len(records), err)
	}
}

func TestUnitWorkerSetupDoesNotAdoptForeignKubernetesObjects(t *testing.T) {
	t.Parallel()
	owner := journal.NewOwner()
	ownership := (&journal.Deployment{Owner: owner, Suite: "workers-fixture"}).Ownership()
	const namespace = "lab-workers"
	const firstUID = "namespace-original"
	for _, tc := range []struct {
		name, problem                      string
		owned, missing, replaced, occupied bool
		foreign, relabelled                bool
		checkpoints                        int
	}{
		{name: "missing delegated namespace", missing: true, problem: "delegated namespace is absent"},
		{name: "foreign owned namespace", owned: true, foreign: true, problem: "verify setup namespace"},
		{name: "relabeled namespace", owned: true, relabelled: true, checkpoints: 1, problem: "namespace owner"},
		{name: "replaced namespace", replaced: true, checkpoints: 1, problem: "worker namespace has changed"},
		{name: "occupied Secret", occupied: true, checkpoints: 1, problem: "Secret name is already in use"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var records []setupRecord
			runner := &setupRunner{answer: func(spec command.Spec, _ []byte) (string, error) {
				switch args := strings.Join(spec.Args[2:], " "); {
				case strings.HasPrefix(args, "get namespace "+namespace+" "):
					if tc.missing {
						return "[]", nil
					}
					uid, label := firstUID, owner
					if tc.replaced && len(records) != 0 {
						uid = "namespace-replacement"
					}
					if tc.foreign || tc.relabelled && len(records) != 0 {
						label = "other-owner"
					}
					return fmt.Sprintf(`[{"name":%q,"uid":%q,"resourceVersion":"1","labels":{%q:%q}}]`, namespace, uid, journal.OwnerLabel, label), nil
				case tc.occupied && strings.HasPrefix(args, "get secret worker "):
					return `[{"name":"worker","namespace":"lab-workers","uid":"foreign-secret","resourceVersion":"2"}]`, nil
				default:
					t.Fatalf("setup attempted an unexpected Kubernetes command: %q", args)
					return "", errors.New("unexpected request")
				}
			}}
			k := &kube.Kubectl{Runner: runner}
			err := applySetup(t.Context(), k, ownership, namespaceInput{Name: namespace, Owned: &tc.owned}, []kubeSecret{{Name: "worker"}}, func(record setupRecord) error {
				records = append(records, record)
				return nil
			})
			if err == nil || !strings.Contains(err.Error(), tc.problem) || len(records) != tc.checkpoints {
				t.Fatalf("expected %q and %d checkpoints, got %v and %+v", tc.problem, tc.checkpoints, err, records)
			}
			for _, record := range records {
				if record.NamespaceUID != firstUID || record.Status != "applying" || len(record.Secrets) != 0 {
					t.Fatalf("the recovery record claimed a foreign object: %+v", record)
				}
			}
		})
	}
}

func TestUnitSetupCleanupPublishesDiagnosticsForTheRecordedNamespace(t *testing.T) {
	t.Parallel()
	owner := journal.NewOwner()
	for _, uid := range []string{"namespace-uid", "replacement"} {
		t.Run(uid, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			config := filepath.Join(dir, "kubeconfig")
			if err := os.WriteFile(config, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			workloads := 0
			fixture := &setupRunner{answer: func(spec command.Spec, _ []byte) (string, error) {
				args := strings.Join(spec.Args[2:], " ")
				switch {
				case args == "get namespace test-workers --ignore-not-found -o jsonpath-as-json={.metadata}":
					return fmt.Sprintf(`[{"name":"test-workers","uid":%q,"resourceVersion":"2","labels":{%q:%q}}]`,
						uid, journal.OwnerLabel, owner), nil
				case strings.HasPrefix(args, "get nodes "):
					workloads++
					return "node account=fixture-account\n", nil
				case strings.HasPrefix(args, "get secrets ") && !strings.Contains(args, "-o name") &&
					!strings.Contains(args, "-o custom-columns="):
					return "", fmt.Errorf("read Secret contents: %s", args)
				default:
					return "", nil
				}
			}}
			redactor := &evidence.Redactor{}
			redactor.Identifiers(map[string]string{"account_id": "fixture-account"})
			k := &kube.Kubectl{Runner: fixture, Kubeconfig: config}
			record := setupRecord{Namespace: "test-workers", NamespaceOwned: true, NamespaceUID: "namespace-uid"}
			diagnosis := kube.Diagnosis{Directory: dir, Where: "azure", Phase: "cleanup", Namespace: record.Namespace, Redactor: redactor}
			if err := diagnoseSetupCleanup(t.Context(), k, owner, record, diagnosis); err != nil {
				t.Fatal(err)
			}
			log := filepath.Join(dir, evidence.Directory, "azure-kubernetes-cleanup.log")
			if uid != record.NamespaceUID {
				if workloads != 0 {
					t.Fatal("read workloads in the replacement namespace")
				}
				if _, err := os.Stat(log); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("published diagnostics for the replacement namespace: %v", err)
				}
				return
			}
			raw, err := repofiles.Read(t, log)
			if err != nil || workloads != 1 || !strings.Contains(string(raw), "account=[account_id]") ||
				strings.Contains(string(raw), "fixture-account") || strings.Contains(string(raw), "read Secret contents") {
				t.Fatalf("incomplete or unredacted cleanup diagnostics: %s (%v)", raw, err)
			}
		})
	}
}

func TestUnitDelegatedCleanupRemovesOnlyTheRecordedSecret(t *testing.T) {
	t.Parallel()
	owner := journal.NewOwner()
	for _, uid := range []string{"namespace-uid", "replacement"} {
		t.Run(uid, func(t *testing.T) {
			t.Parallel()
			deleted := false
			fake := &setupRunner{answer: func(spec command.Spec, options []byte) (string, error) {
				args := strings.Join(spec.Args[2:], " ")
				switch {
				case strings.HasPrefix(args, "get namespace test-workers "):
					return fmt.Sprintf(`[{"name":"test-workers","uid":%q,"resourceVersion":"1","labels":{}}]`, uid), nil
				case strings.HasPrefix(args, "get secret test-pool --namespace test-workers "):
					if deleted {
						return "", nil
					}
					return fmt.Sprintf(`[{"name":"test-pool","namespace":"test-workers","uid":"secret-uid","resourceVersion":"2","labels":{%q:%q}}]`,
						journal.OwnerLabel, owner), nil
				case args == "delete --raw /api/v1/namespaces/test-workers/secrets/test-pool -f -":
					if deleted || !strings.Contains(string(options), `"uid":"secret-uid"`) ||
						!strings.Contains(string(options), `"resourceVersion":"2"`) {
						t.Fatal("secret deletion did not require the recorded identity and observed version")
					}
					deleted = true
					return "", nil
				default:
					t.Fatalf("unexpected kubectl request %q", args)
					return "", errors.New("unexpected request")
				}
			}}
			record := setupRecord{
				Namespace: "test-workers", NamespaceUID: "namespace-uid",
				Secrets: []setupObject{{Name: "test-pool", UID: "secret-uid"}},
			}
			k := &kube.Kubectl{Runner: fake}
			err := removeSetup(t.Context(), k, owner, record, kube.NamespaceDeletion{Namespace: record.Namespace, Bound: time.Minute})
			if uid == record.NamespaceUID {
				if err != nil || !deleted {
					t.Fatalf("recorded Secret was not removed: %v", err)
				}
			} else if !errors.Is(err, ErrStage) || deleted {
				t.Fatalf("cleanup accepted the replacement namespace: %v", err)
			}
		})
	}
}

type setupRunner struct {
	answer func(command.Spec, []byte) (string, error)
}

func (r *setupRunner) Start(spec command.Spec) (command.Process, error) {
	var data []byte
	if spec.Stdin != nil {
		var err error
		data, err = io.ReadAll(spec.Stdin)
		if err != nil {
			return nil, err
		}
	}
	output, err := r.answer(spec, data)
	if err != nil {
		return nil, err
	}
	if _, err := io.WriteString(spec.Stdout, output); err != nil {
		return nil, err
	}
	done := make(chan struct{})
	close(done)
	return setupProcess{done: done}, nil
}

type setupProcess struct{ done <-chan struct{} }

func (p setupProcess) Done() <-chan struct{}                      { return p.done }
func (setupProcess) Wait() error                                  { return nil }
func (setupProcess) Terminate(time.Duration, time.Duration) error { return nil }
