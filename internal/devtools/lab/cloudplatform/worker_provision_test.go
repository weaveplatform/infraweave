package cloudplatform

import (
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

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/onboard"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/lab/suite"
)

func TestUnitWorkerProvisioningAttachesOnlyTheNamespaceItPrepared(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("cloud workflows use POSIX private file modes")
	}
	for _, tc := range []struct {
		name, reportedNamespaceUID string
	}{
		{"prepared namespace", "prepared-namespace"},
		{"replaced namespace", "replacement-namespace"},
	} {
		t.Run(tc.name, func(t *testing.T) { verifyWorkerProvisioning(t, tc.reportedNamespaceUID) })
	}
}

func verifyWorkerProvisioning(t *testing.T, reportedNamespaceUID string) {
	t.Helper()
	const (
		cloud          = "azure"
		preparedUID    = "prepared-namespace"
		clusterID      = "fixture-cluster-id"
		clusterName    = "worker-cluster"
		clusterURL     = "https://cluster.example.test"
		certificate    = "-----BEGIN CERTIFICATE-----\nZmFrZQ==\n-----END CERTIFICATE-----\n"
		hostURL        = "https://host.example.test"
		account, space = "onboarded-account", "onboarded-space"
		secret         = "fixture-controller-secret"
	)
	ctx := t.Context()
	catalog, err := suite.Load()
	if err != nil {
		t.Fatal(err)
	}
	selected, err := catalog.Suite("workers-multicloud")
	if err != nil {
		t.Fatal(err)
	}
	bucket := &fixtureStateBucket{objects: make(map[string]fixtureStateObject)}
	server := httptest.NewServer(bucket)
	t.Cleanup(server.Close)
	store, err := runstate.Open(ctx, testStateSettings(t, t.TempDir(), server.URL))
	if err != nil {
		t.Fatal(err)
	}
	owner := journal.NewOwner()
	state, err := store.Run(owner)
	if err != nil {
		t.Fatal(err)
	}
	revision := strings.Repeat("a", 40)
	digest := "sha256:" + strings.Repeat("b", 64)
	workerImage := "ghcr.io/weaveplatform/infraweave-worker@" + digest
	runnerImage := "ghcr.io/weaveplatform/infraweave-runner-terraform@" + digest
	chosen := Release{moduleRevision: revision, coverage: true, worker: workerArtifacts{
		ControllerImage: workerImage, BootstrapImage: workerImage,
		RunnerImages: map[string]string{"terraform": runnerImage}, Chart: chartArtifact{Version: "1.0.0", SHA256: digest},
	}}
	input := Inputs{
		Identifiers:    map[string]string{"location": "uksouth"},
		ClusterRequest: ClusterRequest{Mode: "create", Name: clusterName},
		Cluster:        Variables{"cluster": json.RawMessage(`{"name":"worker-cluster","mode":"create"}`)},
		Setup:          true,
		Deployment: Variables{
			"namespace":                  json.RawMessage(`{"name":"test-workers","setup_owned":false}`),
			"pools":                      json.RawMessage(`[{"resource_name":"pool","mode":"Managed","capacity":1,"credentials_ref":"pool-key"}]`),
			"management_credentials_ref": json.RawMessage(`{"name":"controller","id_key":"key-id","secret_key":"key-secret"}`),
		},
	}
	stages := WorkerStages{
		State: state, Repository: t.TempDir(), Directory: t.TempDir(), Terraform: "terraform", Revision: revision, RuntimeCoverage: true,
	}
	secretFile := filepath.Join(stages.Directory, "controller.json")
	if err := os.WriteFile(secretFile, []byte(`{"id":"controller-fixture","secret":"`+secret+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	host := &WorkerHost{
		RunnerDex: &RunnerDex{Manifest: deployment.Deployment{Platform: &deployment.DeployedPlatform{
			KeyFiles: map[string]string{onboard.WorkerPoolController: secretFile},
		}}},
		owner: owner, cloud: selected.PlatformCloud(), config: onboard.Config{Platform: onboard.Platform{PublicURL: hostURL}},
		tenant: onboard.Evidence{AccountID: account, RunSpaceID: space},
	}
	inputs := map[string]Inputs{
		cloud: input,
		"aws": {
			Identifiers:    map[string]string{"region": "eu-north-1", "account_id": "123456789012"},
			ClusterRequest: ClusterRequest{Name: "aws-workers", Mode: "create"},
		},
		"google": {
			Identifiers:    map[string]string{"location": "europe-west1", "project_id": "fixture-project"},
			ClusterRequest: ClusterRequest{Name: "google-workers", Mode: "create"},
		},
	}
	if err := stages.Begin(ctx, owner, selected, inputs); err != nil {
		t.Fatal(err)
	}
	api := &setupRecoveryAPI{namespaceUID: preparedUID, secrets: make(map[string]kube.ObjectMetadata)}
	api.beforeCreate = func(doc setupDocument) error {
		if recordedSetup(ctx, t, state, cloud).Status != "applying" || doc.Metadata.Labels[journal.OwnerLabel] != owner {
			return errors.New("attempted Kubernetes setup without a durable owner")
		}
		if doc.Metadata.Name == "controller" && string(doc.Data["key-secret"]) != secret {
			return errors.New("worker controller did not receive its onboarded credential")
		}
		return nil
	}
	clusterOutput := fmt.Sprintf(`{"schema":1,"kind":"worker-cluster","owner":%q,"batch":%q,"provider":%q,
		"id":%q,"name":%q,"owned":true,"endpoint":%q,"ca_certificate":%q,"inventory":[]}`,
		owner, selected.Name, cloud, clusterID, clusterName, clusterURL, certificate,
	)
	hostingOutput := fmt.Sprintf(`{"schema":1,"kind":"worker-hosting","owner":%q,"batch":%q,"cloud":{"provider":%q,"identifiers":{"location":"uksouth"}},
		"cluster":{"id":%q,"name":%q,"owned":true},"namespace":{"name":"test-workers","uid":%q,"owned":false},
		"installation":{"release_name":"workers","chart_version":"1.0.0","chart_sha256":%q},
		"artifacts":{"module_revision":%q,"controller_image":%q,"bootstrap_image":%q,"runner_images":{"terraform":%q}},
		"pools":[{"resource_name":"pool","resource_uid":"pool-uid","mode":"Managed","capacity":1,"credentials_ref":"pool-key"}],"inventory":[]}`,
		owner, selected.Name, cloud, clusterID, clusterName, reportedNamespaceUID, strings.TrimPrefix(digest, "sha256:"), revision, workerImage, workerImage, runnerImage)
	var applied []Stage
	makeStage := func(stage Stage, output string) *fixtureTerraform {
		key := runstate.Prefix + owner + "/" + cloud + "/" + string(stage) + "/" + terraform.StateFile
		return &fixtureTerraform{t: t, stateKey: key, outputs: map[string]string{stageOutput(stage): output}, apply: func() error {
			j, _, err := state.LoadJournal(ctx)
			if err != nil || j.Clouds[cloud].Stages[string(stage)] != "applying" {
				t.Fatalf("Terraform began before the %s intent was recorded: %v", stage, err)
			}
			if stage == Deployment {
				setup := recordedSetup(ctx, t, state, cloud)
				if setup.Status != "applied" || setup.NamespaceUID != preparedUID || len(setup.Secrets) != 2 {
					return errors.New("deployment began before the worker namespace and Secrets were ready")
				}
				root, err := state.Root(cloud, string(Deployment))
				if err != nil {
					return err
				}
				raw, err := root.LoadInputs(ctx)
				var vars struct {
					Pools []struct {
						Account string `json:"account"`
						Space   string `json:"space"`
					} `json:"pools"`
					Server struct {
						Endpoint string `json:"endpoint"`
					} `json:"server"`
					ClusterStage clusterRecord `json:"cluster_stage"` //nolint:tagliatelle // Terraform input key
				}
				if err != nil || json.Unmarshal(raw, &vars) != nil || strings.Contains(string(raw), secret) || len(vars.Pools) != 1 ||
					vars.Pools[0].Account != account || vars.Pools[0].Space != space || vars.Server.Endpoint != hostURL || vars.ClusterStage.ID != clusterID {
					return errors.New("deployment did not receive the recorded tenant, host and cluster without the controller secret")
				}
			}
			bucket.saveState(key)
			applied = append(applied, stage)
			return nil
		}}
	}
	stages.Runner = workerProvisionCommands{
		kubectl: &setupRunner{answer: api.answer},
		terraform: map[string]command.Runner{
			string(Cluster): makeStage(Cluster, clusterOutput), string(Deployment): makeStage(Deployment, hostingOutput),
		},
	}
	got, err := stages.ProvisionWorker(ctx, cloud, testClusterCredential{}, input, host, chosen, *selected.Bounds)
	if !slices.Equal(applied, []Stage{Cluster, Deployment}) {
		t.Fatalf("unexpected worker provisioning sequence %v: %v", applied, err)
	}
	persisted, _, readErr := state.LoadJournal(ctx)
	if readErr != nil || persisted.Clouds[cloud].Stages[string(Deployment)] != "applied" ||
		persisted.Clouds["aws"].Stages[string(Deployment)] != "pending" || persisted.Clouds["google"].Stages[string(Deployment)] != "pending" {
		t.Fatalf("cloud stages did not keep independent deployment checkpoints: %v", readErr)
	}
	controller := persisted.Clouds[cloud].Controller
	if reportedNamespaceUID != preparedUID {
		if !errors.Is(err, ErrStage) || !strings.Contains(err.Error(), "namespace does not match") || got.Execution != nil || len(controller) != 0 {
			t.Fatalf("accepted worker hosting or coverage in a replacement namespace: %v", err)
		}
		return
	}
	if err != nil || got.Execution == nil || got.NamespaceUID != preparedUID || got.Execution.PoolUID != "pool-uid" || got.Execution.Image != runnerImage ||
		!strings.Contains(string(controller), preparedUID) {
		t.Fatalf("manifest and coverage did not attach to the prepared pool: %v", err)
	}
}

type workerProvisionCommands struct {
	kubectl   command.Runner
	terraform map[string]command.Runner
}

func (r workerProvisionCommands) Start(spec command.Spec) (command.Process, error) {
	if spec.Path == "kubectl" {
		return r.kubectl.Start(spec) //nolint:wrapcheck // the fake returns its process or command error
	}
	if spec.Path == "terraform" && len(spec.Args) != 0 {
		if stage := r.terraform[filepath.Base(spec.Args[0])]; stage != nil {
			return stage.Start(spec) //nolint:wrapcheck // the fake returns its process or command error
		}
	}
	return nil, fmt.Errorf("unexpected worker provisioning command %s", spec.Path)
}
