package dockerservices

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
)

func TestUnitCoveredServerBuildReturnsTheToolDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name, fail, architecture, digest, want string
		missingDirectory                       bool
	}{
		{name: "daemon", fail: "info", want: "daemon architecture"},
		{name: "architecture", architecture: "riscv64", want: "unsupported Docker architecture"},
		{name: "context", architecture: "aarch64", missingDirectory: true, want: "create build context"},
		{name: "compile", architecture: "aarch64", fail: "go", want: "compiler rejected the source"},
		{name: "image", architecture: "x86_64", fail: "build", want: "Docker rejected the build context"},
		{name: "digest", architecture: "x86_64", digest: "mutable:tag", want: "did not return a content ID"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := New(Settings{Docker: "docker"}, t.TempDir())
			p.Runner = deployedCommand(func(s command.Spec) error {
				verb := s.Args[0]
				if s.Path == "go" {
					verb = "go"
				}
				if verb == tc.fail {
					if s.Stderr != nil {
						_, _ = fmt.Fprintln(s.Stderr, tc.want)
					}
					return &command.ExitError{Code: 1}
				}
				switch {
				case s.Path == "go":
					return nil
				case s.Args[0] == "info":
					_, err := fmt.Fprintln(s.Stdout, tc.architecture)
					return err
				case s.Args[0] == "build":
					_, err := fmt.Fprintln(s.Stdout, tc.digest)
					return err
				default:
					t.Errorf("unexpected command: %s %q", s.Path, s.Args)
				}
				return nil
			})
			run := platform.Run{Owner: journal.NewOwner(), Directory: t.TempDir()}
			if tc.missingDirectory {
				run.Directory = filepath.Join(run.Directory, "missing")
			}
			image, err := p.buildServerImage(t.Context(), run)
			if image != "" || !errors.Is(err, errImage) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("image %q, error %v, want %q", image, err, tc.want)
			}
		})
	}
}

func TestUnitDeployedCoverageRequiresTheOwnedServerCounters(t *testing.T) {
	for _, tc := range []struct {
		name, fail, want string
		unavailable      bool
	}{
		{name: "stop fails", fail: "stop", want: "docker stop"},
		{name: "missing run directory", unavailable: true, want: "server coverage"},
		{name: "copy fails", fail: "cp", want: "docker cp"},
		{name: "metadata only", want: "coverage metadata or counters missing"},
		{name: "complete"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := New(Settings{Docker: "docker"}, t.TempDir())
			container := strings.Repeat("a", 64)
			var stopped bool
			p.Runner = deployedCommand(func(s command.Spec) error {
				if tc.fail == s.Args[0] {
					return &command.ExitError{Code: 1}
				}
				switch s.Args[0] {
				case "stop":
					stopped = s.Args[len(s.Args)-1] == container
				case "cp":
					if !stopped || s.Args[1] != container+":/tmp/." {
						t.Errorf("copy did not follow a stop of the owned server: %q", s.Args)
					}
					files := []string{"covmeta.fixture", "unrelated.log"}
					if tc.want == "" {
						files = append(files, "covcounters.fixture")
					}
					for _, file := range files {
						if err := os.WriteFile(filepath.Join(s.Args[2], file), []byte("fixture"), 0o600); err != nil {
							return err
						}
					}
				default:
					t.Errorf("unexpected Docker command: %q", s.Args)
				}
				return nil
			})
			directory := t.TempDir()
			if tc.unavailable {
				directory = filepath.Join(directory, "missing")
			}
			err := p.collectServerCoverage(t.Context(), directory, container)
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Errorf("coverage error %v, want %q", err, tc.want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(directory, "coverage", "server", "covcounters.fixture")); err != nil {
				t.Error(err)
			}
			if _, err := os.Stat(filepath.Join(directory, "coverage", "server", "unrelated.log")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("unrelated container file was retained: %v", err)
			}
		})
	}
}

func TestUnitDeployedRejectsAServerImageOtherThanTheOwnedBuild(t *testing.T) {
	d := &deployedRun{image: "sha256:" + strings.Repeat("a", 64)}
	s := Services{Server: &serverOutput{
		Container: strings.Repeat("b", 64),
		Image:     "sha256:" + strings.Repeat("c", 64),
	}}
	p := New(Settings{}, t.TempDir())
	err := p.startDeployed(t.Context(), platform.Run{Directory: t.TempDir()}, d, s)
	if !errors.Is(err, ErrOutput) || d.server != nil {
		t.Fatalf("unowned image assigned to the run: %v, %v", d.server, err)
	}
}

type deployedCommand func(command.Spec) error

func (run deployedCommand) Start(s command.Spec) (command.Process, error) {
	err := run(s)
	done := make(chan struct{})
	close(done)
	return deployedProcess{done: done, err: err}, nil
}

type deployedProcess struct {
	done <-chan struct{}
	err  error
}

func (p deployedProcess) Done() <-chan struct{} { return p.done }
func (p deployedProcess) Wait() error           { return p.err }
func (p deployedProcess) Terminate(time.Duration, time.Duration) error {
	return nil
}
