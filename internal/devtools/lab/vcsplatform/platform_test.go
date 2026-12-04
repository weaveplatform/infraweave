package vcsplatform

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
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
				Provider: name, Repository: filepath.Join("..", "..", "..", ".."), Terraform: "fixture-terraform",
				Env: env, Local: local, Runner: cleanupRunner{terraform: fake, executable: "fixture-terraform"},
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
			if m.VCS.TerraformExecutable != "fixture-terraform" {
				t.Fatalf("hook Terraform executable = %q", m.VCS.TerraformExecutable)
			}
			env = p.ScenarioEnvironment(j.Owner)
			if providerValue(env, "INFRAWEAVE_TEST_VCS_NAMESPACE") != "group" || providerValue(env, "INFRAWEAVE_TEST_VCS_TOKEN") == "" {
				t.Error("the scenario process did not receive provider outputs")
			}
			if redactor := p.ScenarioRedactor(j.Owner); redactor == nil || redactor.Scrub("test-admin-token") != "[redacted VCS credential]" {
				t.Error("the scenario evidence would expose the provider's administrator token")
			}
			if err := p.Diagnostics(t.Context(), r); err != nil {
				t.Fatal(err)
			}
			cleanup, err := p.Down(t.Context(), r)
			if err != nil || !cleanup.Passed || fake.applied || fixture.running || local.running || !fixture.verified {
				t.Fatalf("cleanup = %+v, %v", cleanup, err)
			}
			if _, err := os.Stat(filepath.Join(r.Directory, "coverage", sourceCoverage)); err != nil {
				t.Errorf("source contract coverage was not collected: %v", err)
			}
			if _, err := p.Attach(t.Context(), j); !errors.Is(err, ErrRepositories) || p.ScenarioEnvironment(j.Owner) != nil || p.ScenarioRedactor(j.Owner) != nil {
				t.Errorf("the cleaned provider remained attached: %v", err)
			}
		})
	}
}

func TestUnitVCSPreflightRefusesInvalidOrUnavailableFixtures(t *testing.T) {
	if _, err := New(Settings{Provider: "unknown"}); !errors.Is(err, ErrProvider) {
		t.Errorf("an unknown provider passed: %v", err)
	}
	if _, err := New(Settings{Provider: "gitlab"}); !errors.Is(err, ErrPrerequisite) {
		t.Errorf("missing Docker services passed: %v", err)
	}
	fixtureErr := errors.New("delivery unavailable")
	for _, tc := range []struct {
		name, repo string
		create     func(platform.Run, Settings) (Provider, error)
	}{
		{name: "root missing", repo: t.TempDir()},
		{name: "construct", repo: "../../../..", create: func(platform.Run, Settings) (Provider, error) { return nil, fixtureErr }},
		{name: "delivery check", repo: "../../../..", create: func(platform.Run, Settings) (Provider, error) {
			return &unavailableFixture{err: fixtureErr}, nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			local := &fixtureLocal{}
			p, err := New(Settings{Provider: "gitlab", Repository: tc.repo, Local: local})
			if err != nil {
				t.Fatal(err)
			}
			if tc.create != nil {
				p.definition.newService = tc.create
			}
			r := platform.Run{Directory: t.TempDir(), Owner: journal.NewOwner()}
			if _, err := p.Preflight(t.Context(), r); !errors.Is(err, ErrPrerequisite) || local.running {
				t.Fatalf("fixture preflight = %v; Docker services running = %t", err, local.running)
			}
		})
	}
}

func TestUnitVCSCleanupRefusesAnotherOwnersPrivateInputs(t *testing.T) {
	r := platform.Run{Directory: t.TempDir(), Owner: journal.NewOwner()}
	dir := filepath.Join(r.Directory, "repositories")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, terraform.StateFile), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	inputs := filepath.Join(r.Directory, providerInputs)
	if err := journal.WriteJSON(inputs, privateInputs{Owner: journal.NewOwner(), Provider: "gitlab"}); err != nil {
		t.Fatal(err)
	}
	p, err := New(Settings{Provider: "gitlab", Local: cleanupPlatform{}, Runner: cleanupRunner{err: errors.New("must not contact Docker")}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := p.Down(t.Context(), r)
	if !errors.Is(err, ErrRepositories) || result.Passed || result.PrivateInputsRemoved {
		t.Fatalf("cleanup accepted credentials of another owner: %+v, %v", result, err)
	}
	if _, err := os.Stat(inputs); err != nil {
		t.Errorf("cleanup removed credentials before establishing ownership: %v", err)
	}
}

func TestUnitFailedSourceContractStillLeavesItsRepositoriesOwnedForCleanup(t *testing.T) {
	r := platform.Run{Suite: suite.Suite{Name: "vcs"}, Directory: t.TempDir(), Owner: journal.NewOwner()}
	local := &fixtureLocal{}
	fixture := &fixtureProvider{}
	failingTest := errors.New("source contract could not start")
	fake := &repositoryTerraform{t: t, owner: r.Owner, directory: filepath.Join(r.Directory, "repositories")}
	p, err := New(Settings{
		Provider: "gitlab", Local: local, Runner: cleanupRunner{terraform: fake, err: failingTest},
	})
	if err != nil {
		t.Fatal(err)
	}
	p.definition.newService = func(platform.Run, Settings) (Provider, error) { return fixture, nil }
	j, err := p.Up(t.Context(), r)
	if !errors.Is(err, failingTest) || j.Owner != r.Owner || !fake.applied {
		t.Fatalf("source failure lost repository ownership: %+v, %v", j, err)
	}
	result, err := p.Down(t.Context(), r)
	if err != nil || !result.Passed || !fixture.verified || fixture.running || local.running {
		t.Fatalf("cleanup after source failure = %+v, %v", result, err)
	}
}

func TestUnitVCSUpLeavesItsProviderAloneWhenTheJournalCannotBeWritten(t *testing.T) {
	r := platform.Run{Directory: t.TempDir(), Owner: journal.NewOwner()}
	if err := os.Mkdir(filepath.Join(r.Directory, journal.File), 0o700); err != nil {
		t.Fatal(err)
	}
	p, err := New(Settings{Provider: "gitlab", Local: &fixtureLocal{}})
	if err != nil {
		t.Fatal(err)
	}
	p.definition.newService = func(platform.Run, Settings) (Provider, error) {
		t.Fatal("the provider started without a durable owner journal")
		return nil, ErrRepositories
	}
	if _, err := p.Up(t.Context(), r); err == nil {
		t.Fatal("up accepted an unwritable journal")
	}
}

func TestUnitVCSPropagatesDockerServiceLifecycleFailures(t *testing.T) {
	failed := errors.New("Docker services unavailable")
	p, err := New(Settings{Provider: "gitlab", Local: &fixtureLocal{err: failed}})
	if err != nil {
		t.Fatal(err)
	}
	r := platform.Run{Owner: journal.NewOwner(), Directory: t.TempDir()}
	if _, err := p.Up(t.Context(), r); !errors.Is(err, failed) {
		t.Errorf("up lost the Docker services failure: %v", err)
	}
	if _, err := p.Attach(t.Context(), journal.Deployment{Owner: r.Owner}); !errors.Is(err, failed) {
		t.Errorf("attach lost the Docker services failure: %v", err)
	}
	if err := p.Diagnostics(t.Context(), r); !errors.Is(err, failed) {
		t.Errorf("diagnostics lost the Docker services failure: %v", err)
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
	terraform  command.Runner
	executable string
	err        error
}

func (r cleanupRunner) Start(spec command.Spec) (command.Process, error) {
	if spec.Path == "terraform" || (r.executable != "" && spec.Path == r.executable) {
		return r.terraform.Start(spec)
	}
	if r.err != nil {
		return nil, r.err
	}
	if spec.Path == "go" && spec.Stdout != nil {
		_, _ = io.WriteString(spec.Stdout, "fixture command passed\n")
		for _, arg := range spec.Args {
			if file, ok := strings.CutPrefix(arg, "-coverprofile="); ok {
				if err := os.WriteFile(file, []byte("mode: atomic\n"), 0o600); err != nil {
					return nil, err
				}
			}
		}
	}
	done := make(chan struct{})
	close(done)
	return repositoryProcess{done: done}, nil
}

type fixtureProvider struct{ running, verified bool }

func (p *fixtureProvider) Up(context.Context) error { p.running = true; return nil }

func (*fixtureProvider) Check(context.Context) error { return nil }

func (*fixtureProvider) RepositoryEnv() []string { return []string{"SEED_TOKEN=test-admin-token"} }

func (*fixtureProvider) Delivery(context.Context) (string, string, error) {
	return "https://hooks.example.test", "127.0.0.1:8765", nil
}

func (p *fixtureProvider) Down(context.Context) error { p.running = false; return nil }

func (p *fixtureProvider) VerifyRemoved(_ context.Context, names [2]string) error {
	p.verified = names[0] != "" && names[1] == names[0]+"-other"
	return nil
}

type unavailableFixture struct {
	fixtureProvider
	err error
}

func (p unavailableFixture) Check(context.Context) error { return p.err }

type fixtureLocal struct {
	cleanupPlatform
	running bool
	err     error
}

func (*fixtureLocal) Preflight(context.Context, platform.Run) (platform.Prerequisites, error) {
	return platform.Prerequisites{}, nil
}

func (p *fixtureLocal) Up(_ context.Context, r platform.Run) (journal.Deployment, error) {
	p.running = p.err == nil
	return journal.Deployment{Schema: journal.Schema, Owner: r.Owner, Suite: r.Suite.Name}, p.err
}

func (p *fixtureLocal) Attach(_ context.Context, j journal.Deployment) (deployment.Deployment, error) {
	return deployment.Deployment{Schema: deployment.DeploymentSchema, Owner: j.Owner, Suite: j.Suite}, p.err
}

func (p *fixtureLocal) Down(ctx context.Context, r platform.Run) (journal.Cleanup, error) {
	p.running = false
	return p.cleanupPlatform.Down(ctx, r)
}

func (p *fixtureLocal) Diagnostics(context.Context, platform.Run) error { return p.err }

type cleanupPlatform struct{ platform.Platform }

func (cleanupPlatform) Down(_ context.Context, r platform.Run) (journal.Cleanup, error) {
	return journal.Cleanup{Owner: r.Owner, Passed: true, PrivateInputsRemoved: true}, nil
}
