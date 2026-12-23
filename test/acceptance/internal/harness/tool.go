package harness

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"github.com/testcontainers/testcontainers-go"
)

// toolPath is where a tool's binary is mounted in its container, and
// workspacePath the workspace it runs in, every runner image's working
// directory.
const (
	toolPath      = "/opt/tool"
	workspacePath = "/mnt/workspace"
)

// ErrToolWait is returned when the daemon cannot say how a tool's
// container ended.
var ErrToolWait = errors.New("the tool's container did not end")

// Tool is one process of a tool, such as terraform or tofu, in a
// container of a runner image.
type Tool struct {
	cli *testcontainers.DockerClient
	id  string
}

// ToolRun is what a Tool runs: Bin, mounted read-only, with Args and Env
// in Dir, mounted as the workspace, on Network, labelled Scenario, in a
// container of Image, one Launchers.EnsureRunnerImage prepared, or RunnerImage when it
// is empty. Mounts are further host files, each mounted read-only at
// the container path it maps to, and Stdin, when set, is written to the
// process's standard input, which is then closed. Hosts are further
// host:IP entries of the container's /etc/hosts, such as deps.HostGateway.
type ToolRun struct {
	Scenario, Network, Bin, Dir, Image string
	Env, Args, Hosts                   []string
	Mounts                             map[string]string
	Stdin                              []byte
}

// RunTool starts run's container. It runs as the host's user rather than
// the image's runner, so what the tool writes in the workspace its
// scenario reads and removes; on a Linux host the runner's UID would own
// it.
func (l *Launchers) RunTool(ctx context.Context, run ToolRun) (*Tool, error) {
	image := cmp.Or(run.Image, RunnerImage)
	binds := make([]string, 0, 2+len(run.Mounts))
	binds = append(binds, run.Bin+":"+toolPath+":ro", run.Dir+":"+workspacePath)
	for host, path := range run.Mounts {
		binds = append(binds, host+":"+path+":ro")
	}
	stdin := run.Stdin != nil
	c, err := l.cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{
			Image:       image,
			User:        strconv.Itoa(os.Getuid()) + ":" + strconv.Itoa(os.Getgid()),
			Entrypoint:  []string{toolPath},
			Cmd:         run.Args,
			Env:         run.Env,
			WorkingDir:  workspacePath,
			Labels:      map[string]string{LabelScenario: run.Scenario},
			AttachStdin: stdin,
			OpenStdin:   stdin,
			StdinOnce:   stdin,
		},
		HostConfig: &container.HostConfig{
			Binds:       binds,
			NetworkMode: container.NetworkMode(run.Network),
			ExtraHosts:  run.Hosts,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("the tool's container: %w", err)
	}
	if !stdin {
		if _, err := l.cli.ContainerStart(ctx, c.ID, client.ContainerStartOptions{}); err != nil {
			return nil, fmt.Errorf("the tool's container: %w", err)
		}
		return &Tool{cli: l.cli, id: c.ID}, nil
	}
	att, err := l.cli.ContainerAttach(ctx, c.ID, client.ContainerAttachOptions{
		Stream: true, Stdin: true,
	})
	if err != nil {
		return nil, fmt.Errorf("the tool's standard input: %w", err)
	}
	defer att.Close()
	if _, err := l.cli.ContainerStart(ctx, c.ID, client.ContainerStartOptions{}); err != nil {
		return nil, fmt.Errorf("the tool's container: %w", err)
	}
	if _, err := att.Conn.Write(run.Stdin); err != nil {
		return nil, fmt.Errorf("the tool's standard input: %w", err)
	}
	if err := att.CloseWrite(); err != nil {
		return nil, fmt.Errorf("the tool's standard input: %w", err)
	}
	return &Tool{cli: l.cli, id: c.ID}, nil
}

// Wait waits for the tool to exit, and answers its exit code and what it
// wrote to standard output and to standard error.
func (t *Tool) Wait(ctx context.Context) (code int, stdout, stderr string, err error) {
	w := t.cli.ContainerWait(ctx, t.id, client.ContainerWaitOptions{
		Condition: container.WaitConditionNotRunning,
	})
	select {
	case res := <-w.Result:
		if res.Error != nil {
			return 0, "", "", fmt.Errorf("%w: %s", ErrToolWait, res.Error.Message)
		}
		code = int(res.StatusCode)
	case err := <-w.Error:
		return 0, "", "", fmt.Errorf("%w: %w", ErrToolWait, err)
	}
	logs, err := t.cli.ContainerLogs(ctx, t.id, client.ContainerLogsOptions{
		ShowStdout: true, ShowStderr: true,
	})
	if err != nil {
		return 0, "", "", fmt.Errorf("the tool's output: %w", err)
	}
	defer logs.Close()
	var out, errOut bytes.Buffer
	if _, err := stdcopy.StdCopy(&out, &errOut, logs); err != nil {
		return 0, "", "", fmt.Errorf("the tool's output: %w", err)
	}
	return code, out.String(), errOut.String(), nil
}

// OneShot is what RunOnce runs: a container of Image, pinned by digest,
// with its own entrypoint and user, Args as its command, Env, on Network,
// labelled Scenario.
type OneShot struct {
	Scenario, Network, Image string
	Env, Args                []string
}

// RunOnce pulls run's image when absent, runs one container of it to its
// end, and answers its exit code and what it wrote to standard output and
// to standard error. It removes the container whatever the outcome, so a
// scenario that runs it many times leaves none behind.
func (l *Launchers) RunOnce(ctx context.Context, run OneShot) (code int, stdout, stderr string, err error) {
	if err := l.ensureImage(ctx, run.Image); err != nil {
		return 0, "", "", err
	}
	c, err := l.cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{
			Image:  run.Image,
			Cmd:    run.Args,
			Env:    run.Env,
			Labels: map[string]string{LabelScenario: run.Scenario},
		},
		HostConfig: &container.HostConfig{NetworkMode: container.NetworkMode(run.Network)},
	})
	if err != nil {
		return 0, "", "", fmt.Errorf("the one-shot container of %s: %w", run.Image, err)
	}
	defer func() {
		_, removeErr := l.cli.ContainerRemove(context.WithoutCancel(ctx), c.ID, client.ContainerRemoveOptions{Force: true})
		if removeErr != nil {
			err = errors.Join(err, fmt.Errorf("remove the one-shot container of %s: %w", run.Image, removeErr))
		}
	}()
	if _, err := l.cli.ContainerStart(ctx, c.ID, client.ContainerStartOptions{}); err != nil {
		return 0, "", "", fmt.Errorf("the one-shot container of %s: %w", run.Image, err)
	}
	return (&Tool{cli: l.cli, id: c.ID}).Wait(ctx)
}

// ensureImage pulls image when the daemon lacks it, once per test binary.
// Unlike EnsureRunnerImage it takes any image: test/deps pins each one a
// scenario names.
func (l *Launchers) ensureImage(ctx context.Context, image string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ready[image] {
		return nil
	}
	if err := pullRunnerImage(ctx, l.cli, image); err != nil {
		return err
	}
	if l.ready == nil {
		l.ready = map[string]bool{}
	}
	l.ready[image] = true
	return nil
}
