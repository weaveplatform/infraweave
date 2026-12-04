package vcsplatform

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/lab/suite"
)

func TestUnitProviderLifecycleUsesOneOwnedStagePerRun(t *testing.T) {
	for _, name := range Names() {
		t.Run(name, func(t *testing.T) {
			r := platform.Run{Suite: suite.Suite{Name: "vcs"}, Directory: t.TempDir(), Owner: journal.NewOwner()}
			dir := filepath.Join(r.Directory, "repositories")
			fixture := &fixtureProvider{}
			local := &fixtureLocal{}
			fake := &repositoryTerraform{t: t, owner: r.Owner, directory: dir}
			definition := providers[name]
			var env []string
			for _, key := range definition.required {
				env = append(env, "LAB_"+key+"=fixture")
			}
			p, err := New(Settings{
				Provider: name, Repository: filepath.Join("..", "..", "..", ".."),
				Env: env, Local: local, Runner: cleanupRunner{terraform: fake},
			})
			if err != nil {
				t.Fatal(err)
			}
			p.definition.newService = func(platform.Run, Settings) (Provider, error) { return fixture, nil }
			if _, err := p.Preflight(t.Context(), r); err != nil {
				t.Fatal(err)
			}
			j, err := p.Up(t.Context(), r)
			if err != nil {
				t.Fatal(err)
			}
			if j.Platform != string(suite.PlatformVCS) || j.Provider != name || !fake.applied {
				t.Fatalf("VCS journal or Terraform apply missing: %+v", j)
			}
			m, err := p.Attach(t.Context(), j)
			if err != nil || m.VCS == nil || m.VCS.TerraformDataDirectory != filepath.Join(dir, terraform.DataDirectory) {
				t.Fatalf("attach = %+v, %v", m.VCS, err)
			}
			env = p.ScenarioEnvironment(j.Owner)
			if providerValue(env, "INFRAWEAVE_TEST_VCS_NAMESPACE") != "group" || providerValue(env, "INFRAWEAVE_TEST_VCS_TOKEN") == "" {
				t.Error("the scenario process did not receive provider outputs")
			}
			cleanup, err := p.Down(t.Context(), r)
			if err != nil || !cleanup.Passed || fake.applied || fixture.running || local.running {
				t.Fatalf("cleanup = %+v, %v", cleanup, err)
			}
		})
	}
}

func TestUnitDownResumesOwnedVCSStateAndKeepsInputsUntilCleanupSucceeds(t *testing.T) {
	run := platform.Run{Directory: t.TempDir(), Owner: journal.NewOwner()}
	dir := filepath.Join(run.Directory, "repositories")
	fake := &repositoryTerraform{t: t, owner: run.Owner, directory: dir}
	stage, err := NewRepositoryStage("gitlab", run, RepositorySettings{Repository: t.TempDir(), Runner: fake})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stage.Up(t.Context(), time.Unix(1700000000, 0)); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(run.Directory, providerInputs)
	if err := journal.WriteJSON(file, privateInputs{Owner: run.Owner, Provider: "gitlab"}); err != nil {
		t.Fatal(err)
	}
	dockerErr := errors.New("Docker unavailable")
	runner := &cleanupRunner{terraform: fake, err: dockerErr}
	p, err := New(Settings{Provider: "gitlab", Local: cleanupPlatform{}, Runner: runner})
	if err != nil {
		t.Fatal(err)
	}
	cleanup, err := p.Down(t.Context(), run)
	if !errors.Is(err, dockerErr) || cleanup.Passed || cleanup.PrivateInputsRemoved || fake.applied {
		t.Fatalf("failed cleanup = %+v, %v, repositories applied = %t", cleanup, err, fake.applied)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("cleanup discarded inputs before completing: %v", err)
	}
	runner.err = nil
	for range 2 {
		cleanup, err := p.Down(t.Context(), run)
		if err != nil || !cleanup.Passed || !cleanup.PrivateInputsRemoved {
			t.Fatalf("retry cleanup = %+v, %v", cleanup, err)
		}
	}
	for _, path := range []string{file, filepath.Join(dir, terraform.StateFile)} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("private artifact remains at %s: %v", path, err)
		}
	}
}

type cleanupRunner struct {
	terraform command.Runner
	err       error
}

func (r cleanupRunner) Start(spec command.Spec) (command.Process, error) {
	if spec.Path == "terraform" {
		return r.terraform.Start(spec)
	}
	if r.err != nil {
		return nil, r.err
	}
	if spec.Path == "go" && spec.Stdout != nil {
		_, _ = io.WriteString(spec.Stdout, "fixture command passed\n")
	}
	done := make(chan struct{})
	close(done)
	return repositoryProcess{done: done}, nil
}

type fixtureProvider struct{ running bool }

func (p *fixtureProvider) Up(context.Context) error { p.running = true; return nil }

func (*fixtureProvider) RepositoryEnv() []string { return nil }

func (*fixtureProvider) Delivery(context.Context) (string, string, error) {
	return "https://hooks.example.test", "127.0.0.1:8765", nil
}

func (p *fixtureProvider) Down(context.Context) error { p.running = false; return nil }

type fixtureLocal struct {
	cleanupPlatform
	running bool
}

func (*fixtureLocal) Preflight(context.Context, platform.Run) (platform.Prerequisites, error) {
	return platform.Prerequisites{}, nil
}

func (p *fixtureLocal) Up(_ context.Context, r platform.Run) (journal.Deployment, error) {
	p.running = true
	return journal.Deployment{Schema: journal.Schema, Owner: r.Owner, Suite: r.Suite.Name}, nil
}

func (*fixtureLocal) Attach(_ context.Context, j journal.Deployment) (deployment.Deployment, error) {
	return deployment.Deployment{Schema: deployment.DeploymentSchema, Owner: j.Owner, Suite: j.Suite}, nil
}

func (p *fixtureLocal) Down(ctx context.Context, r platform.Run) (journal.Cleanup, error) {
	p.running = false
	return p.cleanupPlatform.Down(ctx, r)
}

type cleanupPlatform struct{ platform.Platform }

func (cleanupPlatform) Down(_ context.Context, r platform.Run) (journal.Cleanup, error) {
	return journal.Cleanup{Owner: r.Owner, Passed: true, PrivateInputsRemoved: true}, nil
}
