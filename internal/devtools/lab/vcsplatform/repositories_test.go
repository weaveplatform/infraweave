package vcsplatform

import (
	"encoding/json"
	"errors"
	"fmt"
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
)

func TestUnitRepositoriesUsePrivateStateAndRefuseForeignCleanup(t *testing.T) {
	run := platform.Run{Directory: t.TempDir(), Owner: journal.NewOwner()}
	fake := &repositoryTerraform{t: t, owner: run.Owner, directory: filepath.Join(run.Directory, "repositories")}
	settings := RepositorySettings{Repository: t.TempDir(), Runner: fake}
	stage, err := NewRepositoryStage("gitlab", run, settings)
	if err != nil {
		t.Fatal(err)
	}
	got, err := stage.Up(t.Context(), time.Unix(1700000000, 0))
	if err != nil || got.Namespace != "group" || got.Repository != "one" || got.Other != "two" {
		t.Fatalf("apply repositories = %v, %v", got, err)
	}
	if strings.Contains(fmt.Sprintf("%+v", got), got.Token) || strings.Contains(got.String(), got.Token) {
		t.Error("formatting repository outputs exposed the integration token")
	}
	if _, err := stage.Up(t.Context(), time.Now()); !errors.Is(err, ErrRepositories) {
		t.Errorf("second apply = %v, want the stage to refuse adoption", err)
	}
	foreign := journal.NewOwner()
	fake.owner = foreign
	if err := stage.Down(t.Context()); !errors.Is(err, terraform.ErrOwner) || !fake.applied {
		t.Fatalf("foreign cleanup = %v, applied = %v", err, fake.applied)
	}
	fake.owner = run.Owner
	if err := stage.Down(t.Context()); err != nil || fake.applied {
		t.Fatalf("owned cleanup = %v, applied = %v", err, fake.applied)
	}
}

func TestUnitRepositoryReadbackRefusesNamesFromAForeignOwner(t *testing.T) {
	r := platform.Run{Directory: t.TempDir(), Owner: journal.NewOwner()}
	stage, err := NewRepositoryStage("gitlab", r, RepositorySettings{})
	if err != nil {
		t.Fatal(err)
	}
	if _, found, err := stage.repositoryNames(); err != nil || found {
		t.Fatalf("a never-applied stage claims repository names: %t, %v", found, err)
	}
	if err := os.Mkdir(stage.stage.Directory, 0o700); err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{"owner": journal.NewOwner(), "suffix": "1700000000-" + strings.TrimPrefix(r.Owner, "iw-lab-")}
	if err := journal.WriteJSON(filepath.Join(stage.stage.Directory, terraform.VariablesFile), vars); err != nil {
		t.Fatal(err)
	}
	if _, _, err := stage.repositoryNames(); !errors.Is(err, ErrRepositories) {
		t.Errorf("foreign variable owner = %v", err)
	}
}

func TestUnitRepositoriesRefuseUnknownProvidersAndIncompleteOutputs(t *testing.T) {
	r := platform.Run{Owner: journal.NewOwner()}
	if _, err := NewRepositoryStage("../github", r, RepositorySettings{}); !errors.Is(err, ErrProvider) {
		t.Errorf("unknown provider = %v", err)
	}
	r.Owner = "unowned"
	if _, err := NewRepositoryStage("github", r, RepositorySettings{}); !errors.Is(err, ErrRepositories) {
		t.Errorf("unknown owner = %v", err)
	}
	for _, raw := range []map[string]json.RawMessage{
		{"namespace": json.RawMessage("123")},
		{"namespace": json.RawMessage(`"group"`), "repository": json.RawMessage(`"one"`), "other": json.RawMessage(`"one"`)},
	} {
		if _, err := readRepositories(raw); !errors.Is(err, ErrRepositories) {
			t.Error("malformed provider output passed")
		}
	}
}

func TestUnitBitbucketCleanupUsesTheRunCredentialsWithoutASetupLicence(t *testing.T) {
	r := platform.Run{Owner: journal.NewOwner(), Directory: t.TempDir()}
	s, err := NewRepositoryStage("bitbucket-dc", r, RepositorySettings{
		Env: []string{"TF_VAR_admin_password=test-admin"}, resume: true,
	})
	if err != nil || providerValue(s.stage.Env, "TF_VAR_admin_password") != "test-admin" {
		t.Fatalf("resume without a Bitbucket licence: %v", err)
	}
}

type repositoryTerraform struct {
	t                *testing.T
	owner, directory string
	applied          bool
}

func (f *repositoryTerraform) Start(spec command.Spec) (command.Process, error) {
	args := spec.Args[1:]
	switch args[0] {
	case "init":
		if !strings.Contains(strings.Join(args, " "), "-backend-config=path="+filepath.Join(f.directory, terraform.StateFile)) {
			f.t.Error("Terraform did not use the run's local state")
		}
	case "plan":
		var vars map[string]string
		if err := journal.ReadJSON(filepath.Join(f.directory, terraform.VariablesFile), &vars); err != nil {
			return nil, err
		}
		if vars["owner"] != f.owner || !runSuffix.MatchString(vars["suffix"]) || !strings.HasSuffix(vars["suffix"], strings.TrimPrefix(f.owner, "iw-lab-")) {
			f.t.Error("Terraform did not receive this run's owner and suffix")
		}
		if err := os.WriteFile(filepath.Join(f.directory, terraform.PlanFile), []byte("plan"), 0o600); err != nil {
			return nil, err
		}
	case "apply":
		f.applied = true
		if err := os.WriteFile(filepath.Join(f.directory, terraform.StateFile), []byte("{}"), 0o600); err != nil {
			return nil, err
		}
	case "output":
		if args[len(args)-1] == "namespace" {
			_, _ = io.WriteString(spec.Stdout, `"group"`)
		} else {
			_, _ = io.WriteString(
				spec.Stdout,
				`{"namespace":{"value":"group"},"repository":{"value":"one"},"other":{"value":"two"},"host":{"value":"https://fixture.test"},"token":{"value":"temporary-source-token"}}`,
			)
		}
	case "state":
		if f.applied {
			_, _ = io.WriteString(spec.Stdout, "terraform_data.owner[0]\n")
		}
	case "show":
		_, _ = fmt.Fprintf(spec.Stdout,
			`{"values":{"root_module":{"resources":[{"mode":"managed","type":"terraform_data","values":{"input":{"io.infraweave.lab.owner":%q}}}]}}}`,
			f.owner)
	case "destroy":
		f.applied = false
	default:
		f.t.Errorf("unexpected Terraform command %q", args[0])
	}
	done := make(chan struct{})
	close(done)
	return repositoryProcess{done: done}, nil
}

type repositoryProcess struct{ done <-chan struct{} }

func (p repositoryProcess) Done() <-chan struct{}                      { return p.done }
func (repositoryProcess) Wait() error                                  { return nil }
func (repositoryProcess) Terminate(time.Duration, time.Duration) error { return nil }
