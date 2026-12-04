package vcsplatform

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
)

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
	done := make(chan struct{})
	close(done)
	return repositoryProcess{done: done}, nil
}

type cleanupPlatform struct{ platform.Platform }

func (cleanupPlatform) Down(_ context.Context, r platform.Run) (journal.Cleanup, error) {
	return journal.Cleanup{Owner: r.Owner, Passed: true, PrivateInputsRemoved: true}, nil
}
