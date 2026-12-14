package harness

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/weaveplatform/infraweave/internal/agent/executor/docker"
)

type cleanupDocker interface {
	ContainerList(context.Context, client.ContainerListOptions) (client.ContainerListResult, error)
	ContainerKill(context.Context, string, client.ContainerKillOptions) (client.ContainerKillResult, error)
	ContainerWait(context.Context, string, client.ContainerWaitOptions) client.ContainerWaitResult
	ContainerInspect(context.Context, string, client.ContainerInspectOptions) (client.ContainerInspectResult, error)
	ContainerCreate(context.Context, client.ContainerCreateOptions) (client.ContainerCreateResult, error)
	ContainerStart(context.Context, string, client.ContainerStartOptions) (client.ContainerStartResult, error)
	ContainerRemove(context.Context, string, client.ContainerRemoveOptions) (client.ContainerRemoveResult, error)
	ContainerLogs(context.Context, string, client.ContainerLogsOptions) (client.ContainerLogsResult, error)
}

// handBackBound bounds one run container's hand-back: its SIGKILL, the
// wait for it to stop, and the companion's create, start and exit. The
// daemon answers a SIGKILL once the container stops or, failing that,
// after 10s and a direct kill's 2s more (moby's daemon.Kill). The
// companion only opens directories and exits, in 0.3s to 3.2s on a
// developer host. The bound is those 12s and 3.2s about twice over, for a
// loaded CI host.
const handBackBound = 30 * time.Second

// logTailBound bounds reading a failed container's output for its error.
// The output only explains the failure: a daemon that cannot answer that
// quickly is the failure, and the hook does not wait on it twice.
const logTailBound = 5 * time.Second

// logTailLines is how many lines of a failed container's output its
// error carries.
const logTailLines = 20

func removeContainers(ctx context.Context, cli cleanupDocker, key, value string) error {
	label := key + "=" + value
	list, err := cli.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: client.Filters{}.Add("label", label)})
	if err != nil {
		return fmt.Errorf("docker ps --all --filter label=%s: %w", label, err)
	}
	var errs error
	for _, c := range list.Items {
		if c.Labels[docker.LabelWorker] != "" && c.Labels[docker.LabelRun] != "" {
			if err := handBackContainer(ctx, cli, c.ID); err != nil {
				errs = errors.Join(errs, err)
				continue
			}
		}
		_, err := cli.ContainerRemove(ctx, c.ID, client.ContainerRemoveOptions{Force: true})
		if err != nil && !cerrdefs.IsConflict(err) && !cerrdefs.IsNotFound(err) {
			errs = errors.Join(errs, fmt.Errorf("docker rm --force %s: %w", c.ID, err))
		}
	}
	return errs
}

// A stopped launcher deliberately leaves its runner alive for restart. End it
// before handing back its UID-owned directories, retaining the original mounts
// until the existing runner hand-back protocol has completed successfully.
// Each failure names its call as the docker CLI spells it and how far into
// the shared bound it failed, so a deadline names the call that spent it.
func handBackContainer(ctx context.Context, cli cleanupDocker, id string) (err error) {
	began := time.Now()
	ctx, cancel := context.WithTimeout(ctx, handBackBound)
	defer cancel()
	failed := func(err error, args ...string) error {
		return fmt.Errorf("docker %s, %s into the %s hand-back of run container %s: %w",
			strings.Join(args, " "), time.Since(began).Round(time.Millisecond), handBackBound, id, err)
	}
	if _, err := cli.ContainerKill(ctx, id, client.ContainerKillOptions{Signal: "SIGKILL"}); cerrdefs.IsNotFound(err) {
		return nil
	} else if err != nil && !cerrdefs.IsConflict(err) {
		return failed(err, "kill", "--signal", "SIGKILL", id)
	}
	if err := waitCleanupContainer(ctx, cli, id, false); cerrdefs.IsNotFound(err) {
		return nil
	} else if err != nil {
		return failed(withLogTail(ctx, cli, id, err), "wait", id)
	}
	in, err := cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if cerrdefs.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return failed(err, "inspect", id)
	}
	helper, err := createCleanupContainer(ctx, cli, id, in.Container)
	if err != nil {
		return failed(err, "create", "--volumes-from", id, "--network", "none", "--user", docker.User,
			"--workdir", docker.Workspace, "--entrypoint", docker.BinaryPath, in.Container.Image, "runner", "hand-back")
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), handBackBound)
		defer cancel()
		_, removed := cli.ContainerRemove(cleanup, helper.ID, client.ContainerRemoveOptions{Force: true})
		if removed != nil && !cerrdefs.IsConflict(removed) && !cerrdefs.IsNotFound(removed) {
			err = errors.Join(err, failed(removed, "rm", "--force", helper.ID))
		}
	}()
	if _, err := cli.ContainerStart(ctx, helper.ID, client.ContainerStartOptions{}); err != nil {
		return failed(err, "start", helper.ID)
	}
	if err := waitCleanupContainer(ctx, cli, helper.ID, true); err != nil {
		return failed(withLogTail(ctx, cli, helper.ID, err), "wait", helper.ID)
	}
	return nil
}

func createCleanupContainer(ctx context.Context, cli cleanupDocker, id string, in container.InspectResponse) (client.ContainerCreateResult, error) {
	host := &container.HostConfig{VolumesFrom: []string{id}, NetworkMode: "none"}
	if in.HostConfig != nil {
		host.Runtime = in.HostConfig.Runtime
	}
	options := client.ContainerCreateOptions{
		Config: &container.Config{
			Image: in.Image, User: docker.User, WorkingDir: docker.Workspace,
			Entrypoint: []string{docker.BinaryPath}, Cmd: []string{"runner", "hand-back"},
		},
		HostConfig: host,
	}
	helper, err := cli.ContainerCreate(ctx, options)
	if err == nil {
		return helper, nil
	}
	original := fmt.Errorf("create scenario hand-back: %w", err)
	// Moby reports a missing VolumesFrom source as an invalid parameter.
	// Confirm its disappearance separately; neither an error message nor a
	// failed create proves that the workspace's permissions were handed back.
	if !cerrdefs.IsInvalidArgument(err) && !cerrdefs.IsNotFound(err) {
		return helper, original
	}
	_, current := cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if !cerrdefs.IsNotFound(current) {
		if current != nil {
			return helper, errors.Join(original, fmt.Errorf("reinspect scenario run: %w", current))
		}
		return helper, original
	}
	if in.HostConfig == nil || len(in.HostConfig.Binds) == 0 {
		return helper, original
	}
	// Owned run containers mount the runner, workspace and tools through
	// explicit binds. Retaining those exact binds lets hand-back finish even
	// after the launcher's concurrent removal discards the source container.
	host.VolumesFrom = nil
	host.Binds = slices.Clone(in.HostConfig.Binds)
	helper, err = cli.ContainerCreate(ctx, options)
	if err != nil {
		return helper, errors.Join(original, fmt.Errorf("create retained scenario hand-back: %w", err))
	}
	return helper, nil
}

func waitCleanupContainer(ctx context.Context, cli cleanupDocker, id string, requireSuccess bool) error {
	wait := cli.ContainerWait(ctx, id, client.ContainerWaitOptions{Condition: container.WaitConditionNotRunning})
	select {
	case result := <-wait.Result:
		if result.Error != nil {
			return fmt.Errorf("scenario container wait: %s", result.Error.Message)
		}
		if requireSuccess && result.StatusCode != 0 {
			return fmt.Errorf("scenario container exited %d", result.StatusCode)
		}
		return nil
	case err := <-wait.Error:
		return err //nolint:wrapcheck // the caller distinguishes an already removed container
	case <-ctx.Done():
		return ctx.Err() //nolint:wrapcheck // the bounded caller names this cleanup
	}
}

// withLogTail adds to err the last lines the container id wrote, the Engine
// API's counterpart of a docker command's standard error. It reads them
// under a bound of its own, since err may be ctx's deadline.
func withLogTail(ctx context.Context, cli cleanupDocker, id string, err error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), logTailBound)
	defer cancel()
	logs, lerr := cli.ContainerLogs(ctx, id, client.ContainerLogsOptions{
		ShowStdout: true, ShowStderr: true, Tail: strconv.Itoa(logTailLines),
	})
	if lerr == nil {
		defer logs.Close()
		var out bytes.Buffer
		_, lerr = stdcopy.StdCopy(&out, &out, logs)
		if lerr == nil {
			if tail := strings.TrimSpace(out.String()); tail != "" {
				return fmt.Errorf("%w; its output ends:\n%s", err, tail)
			}
			return fmt.Errorf("%w; it wrote no output", err)
		}
	}
	return fmt.Errorf("%w; docker logs --tail %d %s: %w", err, logTailLines, id, lerr)
}
