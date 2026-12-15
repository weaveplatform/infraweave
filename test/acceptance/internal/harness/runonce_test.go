package harness

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/moby/moby/client"
	"github.com/testcontainers/testcontainers-go"

	"github.com/weaveplatform/infraweave/test/deps"
)

// oneShotLaunchers are launchers with a Docker client alone, which is all
// RunOnce needs: it builds nothing and runs no forwarder.
func oneShotLaunchers(t *testing.T) *Launchers {
	t.Helper()
	ctx := t.Context()
	if err := deps.DockerReachable(ctx); err != nil {
		if os.Getenv(EnvRequireDocker) == "1" {
			t.Fatal(err)
		}
		t.Skip(err)
	}
	cli, err := testcontainers.NewDockerClientWithOpts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	l := &Launchers{cli: cli}
	t.Cleanup(func() { _ = l.Close(context.WithoutCancel(ctx)) })
	return l
}

// oneShotScenario is a label value no other test's containers carry.
func oneShotScenario(t *testing.T) string {
	t.Helper()
	return "run-once-" + filepath.Base(filepath.Dir(t.TempDir()))
}

// The tester the scim-protocol-compliance capability profile runs prints
// its usage through its own entrypoint, scim2, which has no --version:
// RunOnce passes Args as the command and hands back what the process
// wrote and how it exited.
func TestAccRunOnceReturnsTheContainersOutputAndExitCode(t *testing.T) {
	l := oneShotLaunchers(t)
	code, stdout, stderr, err := l.RunOnce(t.Context(), OneShot{
		Scenario: oneShotScenario(t), Image: deps.ImageSCIM2CLI, Args: []string{"--help"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if code != 0 || strings.TrimSpace(stdout+stderr) == "" {
		t.Errorf("scim2 --help exits %d with stdout %q and stderr %q; want 0 and its usage", code, stdout, stderr)
	}
	code, _, _, err = l.RunOnce(t.Context(), OneShot{
		Scenario: oneShotScenario(t), Image: deps.ImageSCIM2CLI, Args: []string{"--no-such-option"},
	})
	if err != nil || code == 0 {
		t.Errorf("scim2 --no-such-option exits %d, %v; want a non-zero exit and no error", code, err)
	}
}

// Every container RunOnce creates is gone when it returns, stopped ones
// included, on success and on a failed run alike.
func TestAccRunOnceRemovesItsContainer(t *testing.T) {
	l := oneShotLaunchers(t)
	ctx := t.Context()
	scenario := oneShotScenario(t)
	t.Cleanup(func() { _ = l.Remove(context.WithoutCancel(ctx), LabelScenario, scenario) })
	for _, args := range [][]string{{"--help"}, {"--no-such-option"}} {
		if _, _, _, err := l.RunOnce(ctx, OneShot{Scenario: scenario, Image: deps.ImageSCIM2CLI, Args: args}); err != nil {
			t.Fatal(err)
		}
		list, err := l.cli.ContainerList(ctx, client.ContainerListOptions{
			All: true, Filters: client.Filters{}.Add("label", LabelScenario+"="+scenario),
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(list.Items) != 0 {
			t.Errorf("scim2 %v leaves %d containers labelled %s", args, len(list.Items), scenario)
		}
	}
}
