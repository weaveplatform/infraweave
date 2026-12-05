package cloudplatform

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/dockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/suite"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

func TestUnitWorkerPreflightAdmitsOnlyTheRecordedRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the worker runner requires POSIX private file modes")
	}
	catalog, err := suite.Load()
	if err != nil {
		t.Fatal(err)
	}
	selected, err := catalog.Suite("workers-aws")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, problem, platform, dirty, capacity string
		tools                                    []string
		noCoverage, occupied                     bool
	}{
		{name: "valid preflight", tools: []string{"kubectl", "test-credential"}, dirty: "!! test/terraform/cloud/aws/terraform.tfstate\x00"},
		{name: "unsupported runner", platform: "darwin", problem: "requires a Linux"},
		{name: "modified Terraform roots", dirty: " M versions.tf\x00", problem: "commit the changes"},
		{name: "ignored default variables", dirty: "!! test/terraform/cloud/aws/terraform.tfvars\x00", problem: "remove ignored Terraform inputs"},
		{name: "ignored automatic variables", dirty: "!! test/terraform/cloud/aws/private.auto.tfvars\x00", problem: "remove ignored Terraform inputs"},
		{name: "ignored override", dirty: "!! test/terraform/cloud/aws/local_override.tf\x00", problem: "remove ignored Terraform inputs"},
		{name: "release has no coverage", noCoverage: true, problem: "instrumented preview"},
		{name: "kubectl missing", problem: "kubectl is required"},
		{name: "pool has no capacity", capacity: "0", tools: []string{"kubectl"}, problem: "worker pool with at least one slot"},
		{name: "credential plugin missing", tools: []string{"kubectl"}, problem: "needs the Kubernetes credential tool"},
		{name: "state already exists", tools: []string{"kubectl", "test-credential"}, occupied: true, problem: "recovery objects remain"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			repo := repofiles.Root(t)
			owner, revision := journal.NewOwner(), strings.Repeat("a", 40)
			bin := t.TempDir()
			t.Setenv("PATH", bin)
			for _, name := range tc.tools {
				if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			key := runstate.Prefix + owner + "/" + journal.File
			bucket := &fixtureStateBucket{objects: make(map[string]fixtureStateObject)}
			if tc.occupied {
				bucket.saveState(key)
			}
			server := httptest.NewServer(bucket)
			t.Cleanup(server.Close)
			state := testStateSettings(t, t.TempDir(), server.URL)
			workers, image := writePreviewManifests(t, revision, !tc.noCoverage)
			input := filepath.Join(t.TempDir(), "cloud-input.json")
			capacity := tc.capacity
			if capacity == "" {
				capacity = "1"
			}
			document := `{"cloud":{"provider":"aws","identifiers":{"region":"eu-north-1"}},"cluster":{},"platform":{},
                "deployment":{"cluster":{"name":"lab-workers","mode":"create"},
                "namespace":{"name":"lab-workers","setup_owned":false},
                "management_credentials_ref":{"name":"controller","id_key":"key-id","secret_key":"key-secret"},
                "pools":[{"mode":"Managed","capacity":` + capacity + `,"resource_name":"lab","credentials_ref":"lab-key"}]}}`
			if err := os.WriteFile(input, []byte(document), 0o600); err != nil {
				t.Fatal(err)
			}
			runner := workerPreflightCommands{revision: revision, modified: tc.dirty}
			local := dockerservices.New(dockerservices.Settings{}, repo)
			local.Runner = runner
			p := New(Settings{
				Repository: repo, Local: local, Runner: runner, State: state, WorkerArtifacts: workers, ServerImage: image,
				Inputs: map[string]string{"aws": input}, Providers: map[string]WorkerProvider{"aws": &preflightWorkerProvider{}},
			})
			run := platform.Run{Suite: selected, Platform: selected.Platform, Owner: owner, Directory: t.TempDir(), Revision: revision}
			runnerOS := tc.platform
			if runnerOS == "" {
				runnerOS = "linux"
			}
			pre, err := p.preflight(ctx, run, runnerOS, "arm64")
			if tc.problem != "" {
				if err == nil || !strings.Contains(err.Error(), tc.problem) || p.current != nil {
					t.Fatalf("preflight = %v, want %q without a provisionable run", err, tc.problem)
				}
				return
			}
			if err != nil || pre.TerraformVersion != deps.Terraform.Version || p.current == nil || !p.current.stages.RuntimeCoverage {
				t.Fatalf("preflight rejected a valid run: %+v, %v", pre, err)
			}
			if _, _, err := p.current.stages.State.LoadJournal(ctx); !errors.Is(err, runstate.ErrMissing) {
				t.Fatalf("preflight changed remote state: %v", err)
			}
			verifyPreflightBinding(t, p, run)
			bucket.saveState(key)
			if got, err := p.Up(ctx, run); !errors.Is(err, runstate.ErrChanged) || got.Owner != "" {
				t.Fatalf("Up accepted an owner claimed since preflight: %v", err)
			}
			if _, err := journal.Read(run.Directory); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("a claim conflict left a local receipt for another run: %v", err)
			}
		})
	}
}

func verifyPreflightBinding(t *testing.T, p *Platform, run platform.Run) {
	t.Helper()
	for _, change := range []func(*platform.Run){
		func(r *platform.Run) { r.Owner = journal.NewOwner() },
		func(r *platform.Run) { r.Revision = strings.Repeat("b", 40) },
		func(r *platform.Run) { r.Directory = t.TempDir() },
		func(r *platform.Run) { r.Suite.Digest = "another-definition" },
		func(r *platform.Run) { r.Suite.Clouds = []string{"aws", "azure"} },
		func(r *platform.Run) {
			bounds := *r.Suite.Bounds
			bounds.VCPUs++
			r.Suite.Bounds = &bounds
		},
	} {
		altered := run
		change(&altered)
		if _, err := p.Up(t.Context(), altered); !errors.Is(err, ErrStage) {
			t.Fatalf("Up accepted changes after preflight: %v", err)
		}
		if _, err := journal.Read(altered.Directory); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("Up wrote a receipt for a different prepared run: %v", err)
		}
	}
}

func writePreviewManifests(t *testing.T, revision string, coverage bool) (string, string) {
	t.Helper()
	dir := t.TempDir()
	workers, server := filepath.Join(dir, "workers.json"), filepath.Join(dir, "server.json")
	hash := "sha256:" + strings.Repeat("c", 64)
	for path, value := range map[string]published{
		server: {Schema: 1, Kind: "server-image", Coverage: coverage, workerArtifacts: workerArtifacts{Revision: revision}, Image: "ghcr.io/weaveplatform/infraweave@" + hash},
		workers: {Schema: 1, Kind: "worker-artifacts", Coverage: coverage, workerArtifacts: workerArtifacts{
			Revision: revision, ControllerImage: "ghcr.io/weaveplatform/infraweave-worker@" + hash, BootstrapImage: "ghcr.io/weaveplatform/infraweave-worker@" + hash,
			Chart:        chartArtifact{Source: "oci://ghcr.io/weaveplatform/charts/workers", Version: "1.0.0", Digest: hash, SHA256: hash},
			RunnerImages: map[string]string{"terraform": "ghcr.io/weaveplatform/infraweave-runner-terraform@" + hash},
		}},
	} {
		if err := journal.WriteJSON(path, value); err != nil {
			t.Fatal(err)
		}
	}
	return workers, server
}

type preflightWorkerProvider struct{ recoveryWorkerProvider }

func (*preflightWorkerProvider) Identifiers() map[string]*regexp.Regexp {
	return map[string]*regexp.Regexp{"region": regexp.MustCompile(`^eu-north-1$`)}
}

func (*preflightWorkerProvider) CheckQuota(_ context.Context, _ map[string]string, vcpus int, creating bool) error {
	if vcpus != 16 || !creating {
		return errors.New("preflight did not check the new cluster and suite quota")
	}
	return nil
}

type workerPreflightCommands struct{ revision, modified string }

func (r workerPreflightCommands) Start(spec command.Spec) (command.Process, error) {
	var output string
	switch {
	case spec.Path == "docker" && slices.Equal(spec.Args, []string{"version", "--format", "{{.Server.Version}}"}):
		output = "fixture-docker-version\n"
	case spec.Path == "terraform" && slices.Equal(spec.Args, []string{"version", "-json"}):
		output = fmt.Sprintf(`{"terraform_version":%q}`, deps.Terraform.Version)
	case spec.Path == "git" && slices.Equal(spec.Args, []string{"rev-parse", "HEAD"}):
		output = r.revision + "\n"
	case spec.Path == "git" && len(spec.Args) == 11 && slices.Equal(spec.Args[:6], []string{"status", "--porcelain", "-z", "--untracked-files=all", "--ignored=matching", "--"}):
		output = r.modified
	default:
		return nil, fmt.Errorf("unexpected preflight command %s %v", spec.Path, spec.Args)
	}
	if _, err := io.WriteString(spec.Stdout, output); err != nil {
		return nil, fmt.Errorf("write preflight command output: %w", err)
	}
	done := make(chan struct{})
	close(done)
	return fixtureProcess{done: done}, nil
}
