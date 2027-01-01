package workbench

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"github.com/testcontainers/testcontainers-go"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
	"github.com/weaveplatform/infraweave/internal/platform/runnerimages"
)

// Local is where a public address has to lead.
type Local struct {
	// Listen is the address the front will listen on.
	Listen string
	// Free lets go of Listen, which is held until the front opens: a proof
	// of the address has to listen there itself.
	Free func()
	// Directory is private to the run.
	Directory string
	// Network is the Docker network where Listen reaches the front.
	Network string
	// Docker removes containers.
	Docker *testcontainers.DockerClient
}

// prove proves that public leads to l.
func (l Local) prove(ctx context.Context, public, address string) error {
	l.Free()
	return tunnel.Reach{}.Prove(ctx, public, address) //nolint:wrapcheck // names the address
}

// Address answers a public address that leads to l, and what ends it.
type Address func(ctx context.Context, l Local) (public string, end func(context.Context) error, err error)

// Given is an address of the operator's own, which they have pointed at
// listen, a loopback address and port.
func Given(public string) Address {
	return func(context.Context, Local) (string, func(context.Context) error, error) {
		return public, func(context.Context) error { return nil }, nil
	}
}

// Own is Given once it has proven that the address leads to this machine, so
// that a tunnel that is not up is told before a service is asked to use it.
func Own(public string) Address {
	return func(ctx context.Context, l Local) (string, func(context.Context) error, error) {
		return public, func(context.Context) error { return nil }, l.prove(ctx, public, l.Listen)
	}
}

// Quick is the address of a quick tunnel, which needs no account and is
// another one each time.
func Quick(ctx context.Context, l Local) (string, func(context.Context) error, error) {
	q, end := tunnel.Quick{}, func(context.Context) error { return nil }
	if runtime.GOOS != "linux" {
		q, end = inContainer(l)
	}
	return quick(ctx, l, q.Open, l.prove, end)
}

// quick opens a tunnel and proves that it leads here, and answers what ends
// both the tunnel and its container.
func quick(
	ctx context.Context, l Local,
	open func(ctx context.Context, directory, origin string) (string, func(context.Context) error, error),
	prove func(ctx context.Context, public, address string) error,
	remove func(context.Context) error,
) (string, func(context.Context) error, error) {
	dir := filepath.Join(l.Directory, "tunnel")
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", nil, fmt.Errorf("the tunnel's directory: %w", err)
	}
	end := remove
	public, stop, err := open(ctx, dir, "http://"+l.Listen)
	if err == nil {
		end = func(ctx context.Context) error { return errors.Join(stop(ctx), remove(ctx)) }
		err = prove(ctx, public, l.Listen)
	}
	return public, end, err
}

// inContainer runs the tunnel in a container, because cloudflared is pinned
// for Linux alone. The container has the labels with which testcontainers'
// reaper removes it when this process is killed.
func inContainer(l Local) (tunnel.Quick, func(context.Context) error) {
	name := "infraweave-chat-tunnel-" + filepath.Base(l.Directory)
	remove := func(ctx context.Context) error {
		if err := discard(ctx, l.Docker, "name", "^/"+name+"$"); err != nil {
			return fmt.Errorf("remove the tunnel's container: %w", err)
		}
		return nil
	}
	return tunnel.Quick{
		GOOS: "linux",
		Process: func(ctx context.Context, binary, origin, directory string) (*exec.Cmd, error) {
			// An earlier attempt's container may still have the name.
			if err := remove(ctx); err != nil {
				return nil, err
			}
			native, err := tunnel.Process(ctx, binary, origin, directory)
			if err != nil {
				return nil, err //nolint:wrapcheck // names the tunnel
			}
			args := []string{"run", "--rm", "--name", name, "--network", l.Network, "--user", "0:0", "--volume", directory + ":" + directory}
			for key, value := range testcontainers.GenericLabels() {
				args = append(args, "--label", key+"="+value)
			}
			args = append(args, "--entrypoint", binary, runnerimages.Terraform)
			cmd := exec.CommandContext(ctx, "docker", append(args, native.Args[1:]...)...) //nolint:gosec // the arguments are made here
			// The variables that say how to reach Docker go to its client; the
			// container gets none.
			cmd.Env = os.Environ()
			return cmd, nil
		},
	}, remove
}

// discard removes the containers that filter finds, running or not.
func discard(ctx context.Context, docker *testcontainers.DockerClient, filter, value string) error {
	list, err := docker.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: client.Filters{}.Add(filter, value)})
	errs := []error{err}
	for _, c := range list.Items {
		if _, err := docker.ContainerRemove(ctx, c.ID, client.ContainerRemoveOptions{Force: true}); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// forwarder is the container that has ports of this machine at its own
// loopback address.
func forwarder(binary string, ports ...string) []testcontainers.ContainerCustomizer {
	args := make([]string, 0, 2*len(ports))
	for _, port := range ports {
		args = append(args, "127.0.0.1:"+port, "host.docker.internal:"+port)
	}
	return []testcontainers.ContainerCustomizer{
		testcontainers.WithEntrypoint("/opt/forward"), testcontainers.WithCmd(args...),
		testcontainers.WithHostConfigModifier(func(h *container.HostConfig) { h.Binds = []string{binary + ":/opt/forward:ro"} }),
	}
}

func (b *Bench) publish(ctx context.Context) error {
	public, end, err := b.o.Address(ctx, Local{
		Listen: "127.0.0.1:" + b.frontPort, Free: func() { b.free(b.frontPort) }, Directory: b.Directory, Network: b.network, Docker: b.docker,
	})
	if end != nil {
		b.undo(end)
	}
	b.Public = public
	if _, held := b.held[b.frontPort]; err == nil && !held {
		_, err = b.hold(ctx, b.frontPort)
	}
	return err
}
