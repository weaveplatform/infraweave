package runnerimage

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
)

// The bounds of the contract's commands: a script runs the image's tools,
// which Pulumi's installs and ARM64's emulation make slow; the others
// only read or copy.
const (
	scriptBound = 30 * time.Minute
	queryBound  = 2 * time.Minute
)

// Where the contract scripts are mounted in the image, and where the
// Ansible contract leaves its records: outside the script's own work
// directory, whose trap removes it, in a directory UID 1983 can write.
const (
	testsMount = "/opt/image-tests"
	recordDir  = "/tmp/infraweave-ansible-records"
)

// The test-support image's user and working directory, which the
// acceptance suite's checkouts rely on.
const (
	testSupportUser = "1983:1983"
	workspace       = "/mnt/workspace"
)

// ContractSettings name one runner image the local daemon holds for
// Platform: a tag after bake --load, or repository@digest after docker
// pull --platform.
type ContractSettings struct {
	Kind, Reference, Platform string
	Version                   string // the candidate's tool version; empty: the catalogue's
}

// ImageConfig is the Config object docker image inspect prints, as far as
// the test-support contract reads it.
//
//nolint:tagliatelle // Docker's spelling
type ImageConfig struct {
	User       string `json:"User"`
	WorkingDir string `json:"WorkingDir"`
}

// CheckTestSupport refuses a test-support image that does not run as
// 1983:1983 in /mnt/workspace.
func CheckTestSupport(config ImageConfig) error {
	if config.User != testSupportUser || config.WorkingDir != workspace {
		return fmt.Errorf("%w: test-support user/workspace contract: user %q, working directory %q",
			ErrRunnerImage, config.User, config.WorkingDir)
	}
	return nil
}

// Contract holds the image to its kind's contract by running the scripts
// of deploy/images/tests inside it: test-support runs as its user in its
// workspace and has no shell; Terraform and OpenTofu plan and apply with
// their baked tool and no network; and every other kind passes
// tests/contract.sh, whose Ansible phases leave records Contract copies
// out and checks with CheckAnsibleRecord.
func Contract(ctx context.Context, t image.Tools, s ContractSettings) error {
	if !slices.Contains(Kinds, s.Kind) {
		return fmt.Errorf("%w: %q is none of the kinds %s", ErrRunnerImage, s.Kind, strings.Join(Kinds, ", "))
	}
	if !slices.Contains(platformsWanted, s.Platform) {
		return fmt.Errorf("%w: %q is none of the platforms %s", ErrRunnerImage, s.Platform, strings.Join(platformsWanted, ", "))
	}
	c := contract{t: t, s: s, mount: "type=bind,src=" + filepath.Join(t.Root, filepath.FromSlash(Directory)) + ",dst=" + testsMount + ",readonly"}
	var err error
	switch s.Kind {
	case testSupport:
		err = c.testSupport(ctx)
	case "ansible":
		err = c.ansible(ctx)
	default:
		err = c.tools(ctx)
	}
	if err != nil {
		return err
	}
	return say(t.Stdout, s.Reference+" ("+s.Platform+"): "+s.Kind+" contract passed")
}

// contract is one Contract run: its tools, its settings and the mount of
// deploy/images.
type contract struct {
	t     image.Tools
	s     ContractSettings
	mount string
}

// testSupport inspects the image's user and working directory, then
// starts /bin/sh, which must not exist.
func (c contract) testSupport(ctx context.Context) error {
	var inspected bytes.Buffer
	if err := c.run(ctx, queryBound, "docker image inspect", &inspected, nil, "image", "inspect", c.s.Reference); err != nil {
		return err
	}
	var images []struct {
		Config ImageConfig `json:"Config"` //nolint:tagliatelle // Docker's spelling
	}
	if err := json.Unmarshal(inspected.Bytes(), &images); err != nil {
		return fmt.Errorf("%w: test-support (%s): docker image inspect: %w", ErrRunnerImage, c.s.Platform, err)
	}
	if len(images) != 1 {
		return fmt.Errorf("%w: test-support (%s): docker image inspect printed %d images; want one", ErrRunnerImage, c.s.Platform, len(images))
	}
	if err := CheckTestSupport(images[0].Config); err != nil {
		return err
	}
	var stderr bytes.Buffer
	err := c.run(ctx, queryBound, "/bin/sh", nil, &stderr, "run", "--rm", "--platform", c.s.Platform, c.s.Reference, "/bin/sh")
	if exit := (*command.ExitError)(nil); !errors.As(err, &exit) {
		if err != nil {
			return err
		}
		return fmt.Errorf("%w: test-support must have no shell: /bin/sh started: %s", ErrRunnerImage, stderr.String())
	}
	if !strings.Contains(strings.ToLower(stderr.String()), "no such file") {
		return fmt.Errorf("%w: test-support must have no shell: %s", ErrRunnerImage, stderr.String())
	}
	return nil
}

// tools runs Terraform's and OpenTofu's baked tool without a network,
// then the kind's contract.
func (c contract) tools(ctx context.Context) error {
	if c.s.Kind == "terraform" || c.s.Kind == "opentofu" {
		version := c.s.Version
		if version == "" {
			in, err := ReadInputs(c.t.Root)
			if err != nil {
				return err
			}
			version = in.Tools[c.s.Kind].Version
		}
		if err := c.script(ctx, "tests/baked-tools.sh", []string{"--rm", "--network", "none"}, version); err != nil {
			return err
		}
	}
	return c.script(ctx, "tests/contract.sh", []string{"--rm"}, c.s.Version)
}

// ansible runs the contract in a container it names, copies the three
// phases' records out once it has stopped, and checks them. The
// container is removed however the contract ends.
func (c contract) ansible(ctx context.Context) error {
	suffix := make([]byte, 6)
	if _, err := rand.Read(suffix); err != nil {
		return fmt.Errorf("%w: %w", ErrRunnerImage, err)
	}
	name := "infraweave-contract-" + hex.EncodeToString(suffix)
	dir, err := os.MkdirTemp("", "infraweave-ansible-records-")
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRunnerImage, err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	defer func() {
		_ = c.run(context.WithoutCancel(ctx), queryBound, "docker rm", nil, nil, "rm", "--force", name)
	}()
	if err := c.script(ctx, "tests/contract.sh", []string{"--name", name}, c.s.Version,
		"--env", "INFRAWEAVE_ANSIBLE_RECORD_DIR="+recordDir); err != nil {
		return err
	}
	if err := c.run(ctx, queryBound, "docker cp", nil, nil, "cp", name+":"+recordDir+"/.", dir); err != nil {
		return err
	}
	for _, phase := range Phases {
		raw, err := os.ReadFile(filepath.Join(dir, phase+".jsonl")) //nolint:gosec // the record copied into a temporary directory
		if err != nil {
			return fmt.Errorf("%w: ansible (%s): %w", ErrRunnerImage, c.s.Platform, err)
		}
		if err := CheckAnsibleRecord(raw, phase); err != nil {
			return fmt.Errorf("ansible (%s): %w", c.s.Platform, err)
		}
		_, _ = fmt.Fprintf(discardNil(c.t.Stdout), "ansible (%s): the %s phase's record passed\n", c.s.Platform, phase)
	}
	return nil
}

// script runs /opt/image-tests/<script> in the image with the kind and
// tool version in its environment; before are docker run's flags ahead of
// the platform, and env more of its flags.
func (c contract) script(ctx context.Context, script string, before []string, version string, env ...string) error {
	args := slices.Concat([]string{"run"}, before, []string{
		"--platform", c.s.Platform, "--mount", c.mount,
		"--env", "RUNNER_KIND=" + c.s.Kind, "--env", "RUNNER_TOOL_VERSION=" + version,
	}, env, []string{c.s.Reference, "sh", testsMount + "/" + script})
	return c.run(ctx, scriptBound, script, nil, nil, args...)
}

// run runs docker with args, copying its output to the tools' standard
// output and error and to stdout and stderr when they are set. A failure
// names the kind, the platform and what ran.
func (c contract) run(ctx context.Context, bound time.Duration, what string, stdout, stderr io.Writer, args ...string) error {
	var tail bytes.Buffer
	outs := []io.Writer{discardNil(c.t.Stdout)}
	if stdout != nil {
		outs = append(outs, stdout)
	}
	errs := []io.Writer{discardNil(c.t.Stderr), &tail}
	if stderr != nil {
		errs = append(errs, stderr)
	}
	err := command.Run(ctx, c.t.Runner, command.Spec{
		Path: c.t.Docker, Args: args, Dir: c.t.Root, Stdout: io.MultiWriter(outs...), Stderr: io.MultiWriter(errs...),
		Bound: bound, Label: "docker " + args[0], Progress: c.t.Progress, Where: c.t.Where,
	})
	if err != nil {
		return fmt.Errorf("%w: %s (%s): %s: %w%s", ErrRunnerImage, c.s.Kind, c.s.Platform, what, err, lastLines(tail.String()))
	}
	return nil
}

// keep is how much of a failed command's standard error an error
// carries: the end, which names the failure.
const keep = 4 << 10

// lastLines is the end of a command's output on a line of its own, or
// nothing for no output.
func lastLines(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if len(s) > keep {
		s = "..." + s[len(s)-keep:]
	}
	return "\n" + s
}

// discardNil is w, or io.Discard for none.
func discardNil(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}
