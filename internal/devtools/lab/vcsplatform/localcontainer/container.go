package localcontainer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
)

const dockerBound = time.Minute

var containerID = regexp.MustCompile(`^[a-f0-9]{64}$`)

var errContainer = errors.New("VCS container") //nolint:staticcheck // VCS is an initialism

// Container holds the identity and Docker CLI of an owned fixture.
type Container struct {
	name, owner, docker string
	runner              command.Runner
}

// New selects the label and name required for every cleanup operation.
func New(owner, suffix, docker string, runner command.Runner) (*Container, error) {
	if err := journal.CheckOwner(owner); err != nil {
		return nil, fmt.Errorf("VCS container: %w", err)
	}
	if docker == "" {
		docker = "docker"
	}
	if runner == nil {
		runner = command.Exec{}
	}
	return &Container{name: owner + "-" + suffix, owner: owner, docker: docker, runner: runner}, nil
}

// Name returns the container's run-specific name.
func (c *Container) Name() string { return c.name }

func (c *Container) label() string { return journal.OwnerLabel + "=" + c.owner }

// Up starts the fixture. Env supplies values for named Docker --env flags
// that should never contain credentials as command arguments.
func (c *Container) Up(ctx context.Context, env []string, args ...string) error {
	_, err := c.Docker(ctx, 5*time.Minute, env, append([]string{"run", "--detach", "--name", c.name, "--label", c.label()}, args...)...)
	return err
}

// Docker executes a bounded command and returns its captured output.
func (c *Container) Docker(ctx context.Context, bound time.Duration, env []string, args ...string) (string, error) {
	var out bytes.Buffer
	if err := command.Run(ctx, c.runner, command.Spec{Path: c.docker, Args: args, Env: env, Stdout: &out, Bound: bound}); err != nil {
		return "", fmt.Errorf("VCS container: docker %s: %w", args[0], err)
	}
	return out.String(), nil
}

// Delivery returns the webhook gateway of the provider's bridge network.
func (c *Container) Delivery(ctx context.Context) (publicURL, listen string, err error) {
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return "http://host.docker.internal:8765", "0.0.0.0:8765", nil
	}
	return c.bridgeDelivery(ctx)
}

func (c *Container) bridgeDelivery(ctx context.Context) (publicURL, listen string, err error) {
	raw, err := c.Docker(ctx, dockerBound, nil, "inspect", "--format", "{{range .NetworkSettings.Networks}}{{.Gateway}}{{end}}", c.name)
	if err != nil {
		return "", "", err
	}
	address := strings.TrimSpace(raw)
	if net.ParseIP(address) == nil {
		return "", "", fmt.Errorf("%w: missing Docker bridge gateway", errContainer)
	}
	return "http://" + net.JoinHostPort(address, "8765"), "0.0.0.0:8765", nil
}

// ID reads the container by both exact name and owner label.
func (c *Container) ID(ctx context.Context) (string, error) {
	output, err := c.Docker(ctx, dockerBound, nil, "ps", "--all", "--quiet", "--no-trunc",
		"--filter", "name=^/"+regexp.QuoteMeta(c.name)+"$", "--filter", "label="+c.label())
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(output)
	if id != "" && !containerID.MatchString(id) {
		return "", fmt.Errorf("%w: Docker returned an invalid owner inventory", errContainer)
	}
	return id, nil
}

// Down removes the container and attached anonymous volumes and reads back
// the empty owner inventory.
func (c *Container) Down(ctx context.Context) error {
	id, err := c.ID(ctx)
	if err != nil || id == "" {
		return err
	}
	if _, err := c.Docker(ctx, dockerBound, nil, "rm", "--force", "--volumes", id); err != nil {
		return err
	}
	remaining, err := c.ID(ctx)
	if err != nil {
		return err
	}
	if remaining != "" {
		return fmt.Errorf("%w: the owned container is still present", errContainer)
	}
	return nil
}
