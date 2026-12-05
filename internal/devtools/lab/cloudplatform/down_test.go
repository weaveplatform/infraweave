package cloudplatform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/dockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
	"github.com/weaveplatform/infraweave/test/lab/suite"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

func TestUnitWorkerTeardownPreservesDependenciesOnFailure(t *testing.T) {
	t.Parallel()
	failed := errors.New("fixture cleanup failed")
	for _, tc := range []struct {
		name, failAt string
		want         []string
	}{
		{name: "success", want: []string{"deployment", "setup", "cluster"}},
		{name: "deployment failed", failAt: "deployment", want: []string{"deployment"}},
		{name: "setup failed", failAt: "setup", want: []string{"deployment", "setup"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cloud := &journal.Cloud{
				Setup:  json.RawMessage(`{"namespace":"lab-workers"}`),
				Stages: map[string]string{"deployment": "applied", "cluster": "applied"},
			}
			var calls []string
			record := func(stage string) error {
				calls = append(calls, stage)
				if stage == tc.failAt {
					return failed
				}
				return nil
			}
			_, err := downCloud(t.Context(), "fixture", cloud,
				func(_ context.Context, _ string, stage Stage) (terraform.Destroyed, error) {
					return terraform.Destroyed{}, record(string(stage))
				}, func(context.Context, string, *journal.Cloud) error { return record("setup") })
			if !slices.Equal(calls, tc.want) || tc.failAt == "" && err != nil || tc.failAt != "" && !errors.Is(err, failed) {
				t.Fatalf("teardown ran %v, got error %v", calls, err)
			}
		})
	}
}

func TestUnitWorkerTeardownRetriesTheFailedCloudBeforeOffboarding(t *testing.T) {
	ctx := t.Context()
	owner := journal.NewOwner()
	bucket := &fixtureStateBucket{objects: make(map[string]fixtureStateObject)}
	server := httptest.NewServer(bucket)
	t.Cleanup(server.Close)
	settings := testStateSettings(t, t.TempDir(), server.URL)
	store, err := runstate.Open(ctx, settings)
	if err != nil {
		t.Fatal(err)
	}
	state, err := store.Run(owner)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := suite.Load()
	if err != nil {
		t.Fatal(err)
	}
	selected, err := catalog.Suite("workers-multicloud")
	if err != nil {
		t.Fatal(err)
	}
	stages := WorkerStages{
		State: state, Repository: t.TempDir(), Directory: t.TempDir(),
		Revision: strings.Repeat("a", 40), Terraform: "terraform",
	}
	runner := make(workerTeardownRunner)
	stages.Runner = runner
	loseAzure := true
	cleanup := WorkerCleanup{Providers: make(map[string]ReadbackProvider)}
	failedRoot := "azure/" + string(Deployment)
	roots := seedWorkerTeardown(t, stages, selected, owner, bucket, runner, cleanup.Providers, func(name string) error {
		if name == failedRoot && loseAzure {
			return &command.ExitError{Code: 1}
		}
		return nil
	})
	coverageErr := errors.New("runtime counters unavailable")
	cleanup.CollectCoverage = func(context.Context, *journal.Deployment) error {
		if loseAzure {
			return nil
		}
		return coverageErr
	}
	offboards := 0
	cleanup.Offboard = func(_ context.Context, cloud string, _ *journal.Cloud) error {
		if cloud != selected.PlatformCloud() {
			return fmt.Errorf("offboard requested on worker-only cloud %s", cloud)
		}
		offboards++
		for name, stage := range roots {
			want := 1
			if name == selected.PlatformCloud()+"/"+string(Host) {
				want = 0
			}
			if stage.destroys != want {
				return fmt.Errorf("offboard on %s while %s had %d successful destroys, want %d", cloud, name, stage.destroys, want)
			}
		}
		return nil
	}
	result, err := stages.Down(ctx, cleanup)
	if !errors.Is(err, terraform.ErrFailed) || result.Passed || offboards != 0 || len(bucket.deletions()) != 0 {
		t.Fatalf("failed deployment teardown did not preserve the host and recovery data: %+v, %v", result, err)
	}
	for name, stage := range roots {
		want := 1
		if strings.HasPrefix(name, "azure/") || strings.HasSuffix(name, "/"+string(Host)) {
			want = 0
		}
		if stage.destroys != want {
			t.Errorf("failed teardown destroyed %s %d times, want %d", name, stage.destroys, want)
		}
	}
	current, _, err := state.LoadJournal(ctx)
	if err != nil || current.Clouds["azure"].Stages[string(Cluster)] != "applied" ||
		current.Clouds["google"].Stages[string(Cluster)] != "destroyed" || current.TeardownVerified {
		t.Fatalf("the journal did not record the partial teardown: %v", err)
	}
	loseAzure = false
	recovered, err := store.Run(owner)
	if err != nil {
		t.Fatal(err)
	}
	stages.State, stages.Directory = recovered, t.TempDir()
	result, err = stages.Down(ctx, cleanup)
	if !errors.Is(err, coverageErr) || !result.Passed || result.Owner != owner || offboards != 1 {
		t.Fatalf("replacement runner did not complete teardown despite the coverage failure: %+v, %v", result, err)
	}
	deleted := bucket.deletions()
	if len(deleted) != len(roots)*2+1 || deleted[len(deleted)-1] != runstate.Prefix+owner+"/"+journal.File {
		t.Fatalf("recovery data did not retire with the journal last: %v", deleted)
	}
	path := filepath.Join(stages.Directory, evidence.Directory, "cloud-readback.json")
	raw, err := repofiles.Read(t, path)
	if err != nil {
		t.Fatal(err)
	}
	var report map[string]CloudReadback
	if err := json.Unmarshal(raw, &report); err != nil || len(report) != len(selected.Clouds) {
		t.Fatalf("readback did not report every cloud: %s (%v)", raw, err)
	}
	for _, cloud := range selected.Clouds {
		out, ok := report[cloud]
		if !ok || out.Error != "" || len(out.Remaining) != 0 {
			t.Errorf("readback for %s: %+v", cloud, out)
		}
	}
}

func TestUnitReplacementRunnerResumesAfterTheHostAPIHasBeenDestroyed(t *testing.T) {
	ctx := t.Context()
	bucket := &fixtureStateBucket{objects: make(map[string]fixtureStateObject)}
	server := httptest.NewServer(bucket)
	t.Cleanup(server.Close)
	settings := testStateSettings(t, t.TempDir(), server.URL)
	store, err := runstate.Open(ctx, settings)
	if err != nil {
		t.Fatal(err)
	}
	owner := journal.NewOwner()
	state, err := store.Run(owner)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := suite.Load()
	if err != nil {
		t.Fatal(err)
	}
	selected, err := catalog.Suite("workers-aws")
	if err != nil {
		t.Fatal(err)
	}
	host := selected.PlatformCloud()
	runner := make(workerTeardownRunner)
	stages := WorkerStages{
		State: state, Repository: t.TempDir(), Directory: t.TempDir(), Revision: strings.Repeat("a", 40), Terraform: "terraform", Runner: runner,
	}
	runner["git"] = &fixtureTerraform{t: t, revision: stages.Revision}
	providers := make(map[string]ReadbackProvider)
	interrupt := true
	hostRoot := host + "/" + string(Host)
	roots := seedWorkerTeardown(t, stages, selected, owner, bucket, runner, providers, func(root string) error {
		if root == hostRoot {
			j, _, err := state.LoadJournal(ctx)
			if err != nil {
				return fmt.Errorf("read the journal before host teardown: %w", err)
			}
			if !j.Clouds[host].Offboarded || len(j.Clouds[host].Onboarding) == 0 {
				return errors.New("host Terraform started without durable offboarding proof")
			}
			if interrupt {
				return &command.ExitError{Code: 1}
			}
		}
		return nil
	})
	cleanup := WorkerCleanup{Providers: providers, Offboard: func(context.Context, string, *journal.Cloud) error { return nil }}
	result, err := stages.Down(ctx, cleanup)
	if result.Passed || !errors.Is(err, terraform.ErrFailed) || len(bucket.deletions()) != 0 {
		t.Fatalf("interrupted host deletion must preserve state: %+v, %v", result, err)
	}
	interrupt = false
	replacement := New(Settings{
		Repository: stages.Repository, State: settings, Runner: runner,
		Providers: map[string]WorkerProvider{host: &recoveryWorkerProvider{}}, Local: &dockerservices.Platform{Root: "runner-dex"},
	})
	directory := t.TempDir()
	if err := replacement.RecoverReceipt(ctx, owner, directory); err != nil {
		t.Fatal(err)
	}
	// The recorded onboarding data cannot be used to call the host again.
	result, err = replacement.Down(ctx, platform.Run{Suite: selected, Directory: directory, Owner: owner})
	if err != nil || !result.Passed || !result.PrivateInputsRemoved || roots[hostRoot].destroys != 1 {
		t.Fatalf("replacement runner could not retire the interrupted host: %+v, %v", result, err)
	}
	for _, path := range []string{journal.CleanupFile, filepath.Join(evidence.Directory, "cloud-readback.json")} {
		if _, err := os.Stat(filepath.Join(directory, path)); err != nil {
			t.Errorf("missing recovery proof %s: %v", path, err)
		}
	}
	if _, _, err := state.LoadJournal(ctx); !errors.Is(err, runstate.ErrMissing) {
		t.Fatalf("verified teardown did not retire the remote journal: %v", err)
	}
	record := filepath.Join(directory, journal.CleanupFile)
	before, err := repofiles.Read(t, record)
	if err != nil {
		t.Fatal(err)
	}
	checked, err := replacement.Down(ctx, platform.Run{Suite: selected, Directory: directory, Owner: owner})
	var hostCleanup cloudTeardown
	if err != nil || !checked.Passed || json.Unmarshal(checked.Clouds[host], &hostCleanup) != nil || hostCleanup.Stages[Host].State != "destroyed" {
		t.Fatalf("final cleanup check lost the verified stage results: %+v, %v", checked, err)
	}
	if after, err := repofiles.Read(t, record); err != nil || !bytes.Equal(before, after) {
		t.Fatalf("final cleanup check replaced the verified receipt: %v", err)
	}
}

type recoveryWorkerProvider struct {
	Provider
	fakeReadback
	testClusterCredential
}

func (p recoveryWorkerProvider) CheckIdentity(ctx context.Context, ids map[string]string) error {
	return p.fakeReadback.CheckIdentity(ctx, ids)
}

func seedWorkerTeardown(
	t *testing.T, w WorkerStages, selected suite.Suite, owner string, bucket *fixtureStateBucket,
	runner workerTeardownRunner, providers map[string]ReadbackProvider, beforeDestroy func(string) error,
) map[string]*fixtureTerraform {
	t.Helper()
	ctx := t.Context()
	inputs := make(map[string]Inputs)
	for _, cloud := range selected.Clouds {
		inputs[cloud] = Inputs{ClusterRequest: ClusterRequest{Name: "test-workers", Mode: "create"}}
	}
	j, err := w.newJournal(owner, selected, inputs)
	if err != nil {
		t.Fatal(err)
	}
	prefix := runstate.Prefix + owner + "/"
	vars := fmt.Sprintf(`{"ownership":{"owner":%q}}`, owner)
	roots := make(map[string]*fixtureTerraform)
	for cloud, entry := range j.Clouds {
		providers[cloud] = &fakeReadback{}
		for name := range entry.Stages {
			entry.Stages[name] = "applied"
			root, err := w.State.Root(cloud, name)
			if err != nil {
				t.Fatal(err)
			}
			if err := root.PutInputs(ctx, []byte(vars)); err != nil {
				t.Fatal(err)
			}
			resource := cloud + "/" + name
			stateKey := prefix + resource + "/" + terraform.StateFile
			bucket.saveState(stateKey)
			fixture := &fixtureTerraform{t: t, owner: owner, stateKey: stateKey, beforeDestroy: func(string) error {
				return beforeDestroy(resource)
			}}
			runner[rootPath(w.Repository, cloud, Stage(name))] = fixture
			roots[resource] = fixture
		}
	}
	j.Clouds[j.Platform].Onboarding = json.RawMessage(`{}`)
	if _, err := w.State.PutJournal(ctx, j, ""); err != nil {
		t.Fatal(err)
	}
	return roots
}

type workerTeardownRunner map[string]*fixtureTerraform

func (r workerTeardownRunner) Start(spec command.Spec) (command.Process, error) {
	if spec.Path == "git" && r[spec.Path] != nil {
		return r[spec.Path].Start(spec) //nolint:wrapcheck // preserve the fake command's exit status
	}
	root, ok := strings.CutPrefix(spec.Args[0], "-chdir=")
	fixture := r[root]
	if !ok || fixture == nil {
		return nil, fmt.Errorf("unexpected Terraform root for worker teardown: %v", spec.Args)
	}
	return fixture.Start(spec) //nolint:wrapcheck // preserve the fake command's exit status
}
