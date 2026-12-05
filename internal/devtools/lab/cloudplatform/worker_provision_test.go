package cloudplatform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/onboard"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/lab/suite"
)

func TestUnitWorkerProvisioningAttachesOnlyTheRecordedNamespaceAndArtifacts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("cloud workflows use POSIX private file modes")
	}
	for _, tc := range []struct {
		name, reportedNamespaceUID string
		prepare, wrongImage        bool
	}{
		{name: "lab-prepared namespace", reportedNamespaceUID: "prepared-namespace", prepare: true},
		{name: "replaced lab-prepared namespace", reportedNamespaceUID: "replacement-namespace", prepare: true},
		{name: "manually prepared namespace", reportedNamespaceUID: "prepared-namespace"},
		{name: "replaced manually prepared namespace", reportedNamespaceUID: "replacement-namespace"},
		{name: "missing manually prepared namespace"},
		{name: "different controller image", reportedNamespaceUID: "prepared-namespace", wrongImage: true},
	} {
		t.Run(tc.name, func(t *testing.T) { verifyWorkerProvisioning(t, tc.reportedNamespaceUID, tc.prepare, tc.wrongImage) })
	}
}

func TestUnitAWorkerApplyFailureStopsParallelProvisioningBeforeRecovery(t *testing.T) {
	catalog, err := suite.Load()
	if err != nil {
		t.Fatal(err)
	}
	selected, err := catalog.Suite("workers-multicloud")
	if err != nil {
		t.Fatal(err)
	}
	bounds := *selected.Bounds
	bounds.Parallelism = 2
	selected.Bounds = &bounds
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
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
	stages := WorkerStages{
		State: state, Repository: t.TempDir(), Directory: t.TempDir(), Terraform: "terraform", Revision: strings.Repeat("a", 40),
	}
	inputs := make(map[string]Inputs, len(selected.Clouds))
	providers := make(map[string]WorkerProvider, len(selected.Clouds))
	readback := make(map[string]ReadbackProvider, len(selected.Clouds))
	for _, cloud := range selected.Clouds {
		inputs[cloud] = Inputs{
			ClusterRequest: ClusterRequest{Name: cloud + "-workers", Mode: "create"},
			Deployment:     Variables{"pools": json.RawMessage(`[{"mode":"Managed","capacity":1}]`)},
		}
		provider := &recoveryWorkerProvider{}
		providers[cloud], readback[cloud] = provider, provider
	}
	if err := stages.Begin(ctx, owner, selected, inputs); err != nil {
		t.Fatal(err)
	}
	awsStarted := make(chan struct{})
	awsStopped := make(chan struct{})
	awsRoot := rootPath(stages.Repository, "aws", Cluster)
	azureRoot := rootPath(stages.Repository, "azure", Cluster)
	terraformRuns := make(workerTeardownRunner)
	add := func(cloud, directory string, duringApply func() error) {
		key := runstate.Prefix + owner + "/" + cloud + "/" + string(Cluster) + "/" + terraform.StateFile
		terraformRuns[directory] = &fixtureTerraform{t: t, stateKey: key, owner: owner, apply: func() error {
			bucket.saveState(key)
			return duringApply()
		}, beforeDestroy: func(string) error { return nil }}
	}
	add("aws", awsRoot, func() error { close(awsStarted); return nil })
	add("azure", azureRoot, func() error {
		select {
		case <-awsStarted:
			return &command.ExitError{Code: 1}
		case <-ctx.Done():
			return context.Cause(ctx)
		}
	})
	stages.Runner = interruptedWorkerCommands{terraform: terraformRuns, root: awsRoot, stopped: awsStopped}
	host := &WorkerHost{
		RunnerDex: &RunnerDex{Manifest: deployment.Deployment{Platform: &deployment.DeployedPlatform{}}},
		owner:     owner, cloud: selected.PlatformCloud(), config: onboard.Config{Platform: onboard.Platform{PublicURL: "https://worker-host.example.test"}},
		tenant: onboard.Evidence{AccountID: "run-account", RunSpaceID: "run-space"},
	}
	run := platform.Run{Owner: owner, Suite: selected, Revision: stages.Revision, Platform: selected.Platform, Directory: stages.Directory}
	worker := &workerRun{owner: owner, suite: selected, stages: stages, inputs: inputs, host: host, release: Release{moduleRevision: stages.Revision}}
	p := New(Settings{Providers: providers})
	p.current = worker
	result, err := p.provisionWorkers(ctx, run, worker)
	if !errors.Is(err, terraform.ErrFailed) || !strings.Contains(err.Error(), "azure worker deploy") || result != nil {
		t.Fatalf("partial worker deployment showed as attachable: %v", err)
	}
	select {
	case <-awsStopped:
	default:
		t.Fatal("the parallel AWS apply was still running after the worker failure")
	}
	if _, err := p.Attach(ctx, journal.Deployment{Kind: journal.KindManagedCloudWorkers, Owner: owner}); !errors.Is(err, ErrStage) {
		t.Fatalf("the acceptance harness attached to partial worker hosting: %v", err)
	}
	saved, _, err := state.LoadJournal(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for cloud, want := range map[string]string{"aws": "applying", "azure": "applying", "google": "pending"} {
		if saved.Clouds[cloud].Stages[string(Cluster)] != want {
			t.Errorf("cluster checkpoint for %s = %s, want %s", cloud, saved.Clouds[cloud].Stages[string(Cluster)], want)
		}
	}
	fresh, err := store.Run(owner)
	if err != nil {
		t.Fatal(err)
	}
	stages.State, stages.Directory, stages.Runner = fresh, t.TempDir(), terraformRuns
	cleanup, err := stages.Down(ctx, WorkerCleanup{Providers: readback})
	if err != nil || !cleanup.Passed || terraformRuns[awsRoot].destroys != 1 || terraformRuns[azureRoot].destroys != 1 {
		t.Fatalf("recovery failed to tear down both attempted clusters: %+v, %v", cleanup, err)
	}
	deleted := bucket.deletions()
	if len(deleted) != 5 || deleted[len(deleted)-1] != runstate.Prefix+owner+"/"+journal.File {
		t.Fatalf("recovery did not retire the attempted states and journal: %v", deleted)
	}
}

func TestUnitMulticloudWorkersAttachEachPoolToItsOwnState(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("cloud workflows use POSIX private file modes")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	catalog, err := suite.Load()
	if err != nil {
		t.Fatal(err)
	}
	selected, err := catalog.Suite("workers-multicloud")
	if err != nil {
		t.Fatal(err)
	}
	if selected.Bounds.Parallelism != len(selected.Clouds) {
		t.Fatal("the multicloud suite must provision all selected clouds concurrently")
	}
	owner, revision := journal.NewOwner(), strings.Repeat("a", 40)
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
	workerManifest, serverManifest := writePreviewManifests(t, revision, true)
	release, err := ReadRelease(revision, workerManifest, serverManifest)
	if err != nil {
		t.Fatal(err)
	}
	stages := WorkerStages{State: state, Repository: t.TempDir(), Directory: t.TempDir(), Revision: revision, Terraform: "terraform", RuntimeCoverage: true}
	inputs := make(map[string]Inputs, len(selected.Clouds))
	providers := make(map[string]WorkerProvider, len(selected.Clouds))
	roots := make(workerTeardownRunner)
	allApplying := make(chan struct{})
	var applying atomic.Int32
	for _, cloud := range selected.Clouds {
		name := cloud + "-workers"
		inputs[cloud] = Inputs{
			ClusterRequest: ClusterRequest{Name: name, Mode: "create"},
			Deployment: Variables{
				"namespace": json.RawMessage(`{"name":"test-workers","setup_owned":false}`),
				"pools":     json.RawMessage(`[{"resource_name":"pool","mode":"Managed","capacity":1,"credentials_ref":"pool-key"}]`),
			},
		}
		providers[cloud] = &recoveryWorkerProvider{}
		cluster := fmt.Sprintf(`{"schema":1,"kind":"worker-cluster","owner":%q,"batch":%q,"provider":%q,
			"id":%q,"name":%q,"owned":true,"endpoint":"https://cluster.example.test",
			"ca_certificate":"-----BEGIN CERTIFICATE-----\nZmFrZQ==\n-----END CERTIFICATE-----\n","inventory":[]}`, owner, selected.Name, cloud, cloud+"-id", name)
		hosting := fmt.Sprintf(`{"schema":1,"kind":"worker-hosting","owner":%q,"batch":%q,"cloud":{"provider":%q},
			"cluster":{"id":%q,"name":%q,"owned":true},"namespace":{"name":"test-workers","uid":%q,"owned":false},
			"installation":{"release_name":"workers","chart_version":"1.0.0","chart_sha256":%q},
			"artifacts":{"module_revision":%q,"controller_image":%q,"bootstrap_image":%q,"runner_images":{"terraform":%q}},
			"pools":[{"resource_name":"pool","resource_uid":%q,"mode":"Managed","capacity":1,"credentials_ref":"pool-key"}],"inventory":[]}`,
			owner, selected.Name, cloud, cloud+"-id", name, cloud+"-namespace", strings.TrimPrefix(release.worker.Chart.SHA256, "sha256:"), revision,
			release.worker.ControllerImage, release.worker.BootstrapImage, release.worker.RunnerImages["terraform"], cloud+"-pool")
		for stage, output := range map[Stage]string{Cluster: cluster, Deployment: hosting} {
			key := runstate.Prefix + owner + "/" + cloud + "/" + string(stage) + "/" + terraform.StateFile
			roots[rootPath(stages.Repository, cloud, stage)] = &fixtureTerraform{
				t: t, owner: owner, stateKey: key,
				outputs: map[string]string{stageOutput(stage): output}, apply: func() error {
					if stage == Cluster {
						if applying.Add(1) == int32(len(selected.Clouds)) {
							close(allApplying)
						}
						select {
						case <-allApplying:
						case <-ctx.Done():
							return context.Cause(ctx)
						}
					}
					bucket.saveState(key)
					return nil
				},
			}
		}
	}
	kubectl := &setupRunner{answer: func(spec command.Spec, _ []byte) (string, error) {
		if len(spec.Args) >= 2 && spec.Args[0] == "--kubeconfig" {
			args := spec.Args[2:]
			if slices.Equal(args, []string{"get", "--raw", "/readyz"}) {
				return "ok", nil
			}
			if len(args) >= 3 && slices.Equal(args[:3], []string{"get", "namespace", "test-workers"}) {
				cloud := filepath.Base(filepath.Dir(filepath.Dir(spec.Args[1])))
				return fmt.Sprintf(`[{"name":"test-workers","uid":%q,"resourceVersion":"1"}]`, cloud+"-namespace"), nil
			}
		}
		return "", fmt.Errorf("unexpected worker readiness command %v", spec.Args)
	}}
	stages.Runner = workerCleanupCommands{terraform: roots, kubectl: kubectl}
	if err := stages.Begin(ctx, owner, selected, inputs); err != nil {
		t.Fatal(err)
	}
	host := &WorkerHost{
		RunnerDex: &RunnerDex{Manifest: deployment.Deployment{Platform: &deployment.DeployedPlatform{}}},
		owner:     owner, cloud: selected.PlatformCloud(), config: onboard.Config{Platform: onboard.Platform{PublicURL: "https://worker-host.example.test"}},
		tenant: onboard.Evidence{AccountID: "run-account", RunSpaceID: "run-space"},
	}
	run := platform.Run{Owner: owner, Suite: selected, Revision: revision, Platform: selected.Platform, Directory: stages.Directory}
	p := New(Settings{Providers: providers})
	workers, err := p.provisionWorkers(ctx, run, &workerRun{stages: stages, release: release, inputs: inputs, host: host})
	if err != nil || len(workers) != len(selected.Clouds) {
		t.Fatalf("the multicloud suite did not attach every worker: %v", err)
	}
	checkpoint, _, err := state.LoadJournal(ctx)
	if err != nil || checkpoint.Platform != selected.PlatformCloud() || checkpoint.Clouds[checkpoint.Platform].Stages[string(Host)] != "pending" {
		t.Fatalf("worker provisioning changed the shared host stage: %v", err)
	}
	for i, cloud := range selected.Clouds {
		worker, entry := workers[i], checkpoint.Clouds[cloud]
		kubeconfig := filepath.Join(stages.Directory, "clouds", cloud, "setup", "kubeconfig")
		if worker.Provider != cloud || worker.ClusterID != cloud+"-id" || worker.NamespaceUID != cloud+"-namespace" || worker.Execution == nil ||
			worker.Execution.PoolUID != cloud+"-pool" || worker.Execution.Kubeconfig != kubeconfig || !worker.Execution.Coverage ||
			entry.Stages[string(Cluster)] != "applied" || entry.Stages[string(Deployment)] != "applied" ||
			!strings.Contains(string(entry.Controller), cloud+"-namespace") {
			t.Errorf("%s attached a worker or coverage checkpoint from a different cloud", cloud)
		}
	}
}

type interruptedWorkerCommands struct {
	terraform workerTeardownRunner
	root      string
	stopped   chan struct{}
}

func (r interruptedWorkerCommands) Start(spec command.Spec) (command.Process, error) {
	p, err := r.terraform.Start(spec)
	if err == nil && len(spec.Args) > 1 && spec.Args[0] == "-chdir="+r.root && spec.Args[1] == "apply" {
		return interruptedWorkerApply{fixtureProcess: fixtureProcess{done: r.stopped}, stopped: r.stopped}, nil
	}
	return p, err //nolint:wrapcheck // preserve the fixture command and its exit status
}

type interruptedWorkerApply struct {
	fixtureProcess
	stopped chan struct{}
}

func (p interruptedWorkerApply) Terminate(time.Duration, time.Duration) error {
	close(p.stopped)
	return nil
}

func verifyWorkerProvisioning(t *testing.T, reportedNamespaceUID string, prepare, wrongImage bool) {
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
		Setup:          prepare,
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
		if !prepare {
			return errors.New("setup attempted to modify a manually prepared namespace")
		}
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
	reportedImage := workerImage
	if wrongImage {
		reportedImage = "ghcr.io/weaveplatform/infraweave-worker@sha256:" + strings.Repeat("c", 64)
	}
	hostingOutput := fmt.Sprintf(`{"schema":1,"kind":"worker-hosting","owner":%q,"batch":%q,"cloud":{"provider":%q,"identifiers":{"location":"uksouth"}},
		"cluster":{"id":%q,"name":%q,"owned":true},"namespace":{"name":"test-workers","uid":%q,"owned":false},
		"installation":{"release_name":"workers","chart_version":"1.0.0","chart_sha256":%q},
		"artifacts":{"module_revision":%q,"controller_image":%q,"bootstrap_image":%q,"runner_images":{"terraform":%q}},
		"pools":[{"resource_name":"pool","resource_uid":"pool-uid","mode":"Managed","capacity":1,"credentials_ref":"pool-key"}],"inventory":[]}`,
		owner, selected.Name, cloud, clusterID, clusterName, reportedNamespaceUID, strings.TrimPrefix(digest, "sha256:"), revision, reportedImage, workerImage, runnerImage)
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
				status, secretCount := namespaceObserved, 0
				if prepare {
					status, secretCount = "applied", 2
				}
				if setup.Status != status || setup.NamespaceUID != preparedUID || len(setup.Secrets) != secretCount {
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
		kubectl: &setupRunner{answer: func(spec command.Spec, body []byte) (string, error) {
			if reportedNamespaceUID == "" && len(spec.Args) >= 5 && slices.Equal(spec.Args[2:5], []string{"get", "namespace", "test-workers"}) {
				return "[]", nil
			}
			return api.answer(spec, body)
		}},
		terraform: map[string]command.Runner{
			string(Cluster): makeStage(Cluster, clusterOutput), string(Deployment): makeStage(Deployment, hostingOutput),
		},
	}
	got, err := stages.ProvisionWorker(ctx, cloud, testClusterCredential{}, input, host, chosen, *selected.Bounds)
	if reportedNamespaceUID == "" {
		if !errors.Is(err, ErrStage) || !strings.Contains(err.Error(), "manually prepared namespace is absent") || !slices.Equal(applied, []Stage{Cluster}) {
			t.Fatalf("deployment proceeded without the manually prepared namespace: %v, %v", applied, err)
		}
		return
	}
	if !prepare {
		if cleanupErr := stages.RemoveSetup(ctx, cloud, nil); cleanupErr != nil || len(api.deleted) != 0 || len(api.secrets) != 0 {
			t.Fatalf("cleanup tried to manage the manually prepared namespace or Secrets: %v", cleanupErr)
		}
	}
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
	if wrongImage {
		if !errors.Is(err, ErrStage) || !strings.Contains(err.Error(), "pinned worker artifacts") || got.Execution != nil || len(controller) != 0 {
			t.Fatalf("retained a coverage target or attachment for a controller outside the candidate: %v", err)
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
