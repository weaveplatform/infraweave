package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/devtools/image/runnerimage"
)

// errNoBase is returned for validate-revision without a base revision.
var errNoBase = errors.New("validate-revision needs --base")

// newRunner returns runner, whose subcommands generate, hash and list the
// runner images of deploy/images on what tools returns.
func newRunner(tools func(*cobra.Command) (image.Tools, error)) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "runner",
		Short: "Generate, hash, list, refresh and check the runner images of deploy/images",
		Long: "runner works on the runner images the bake file's runner-<kind> targets build\n" +
			"from deploy/images, pinned by deploy/images/versions.json.",
		Args: cobra.NoArgs,
	}
	cmd.AddCommand(newRunnerGenerate(tools), newRunnerRecipe(tools), newRunnerMatrix(tools), newRunnerValidateRevision(tools), newRunnerRefresh(tools), newRunnerContract(tools))
	return cmd
}

// runnerCommand returns a runner subcommand that loads its settings and
// tools and runs run with them.
func runnerCommand(tools func(*cobra.Command) (image.Tools, error), use, short, long string, run func(*cobra.Command, *Config, image.Tools) error) *cobra.Command {
	return &cobra.Command{
		Use: use, Short: short, Long: long, Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := load(cmd)
			if err != nil {
				return err
			}
			t, err := tools(cmd)
			if err != nil {
				return err
			}
			return run(cmd, c, t)
		},
	}
}

func newRunnerGenerate(tools func(*cobra.Command) (image.Tools, error)) *cobra.Command {
	cmd := runnerCommand(tools, "generate", "Render the runner Dockerfiles' pins and the Go constants of the published images",
		"generate writes versions.json's pins into each runner Dockerfile, which bake builds\n"+
			"as they are, and internal/platform/runnerimages/images.gen.go from\n"+
			"deploy/images/images.lock.json. --check writes nothing and fails naming each file\n"+
			"that differs.",
		func(_ *cobra.Command, c *Config, t image.Tools) error {
			return runnerimage.Generate(t.Root, c.Runner.Generate.Check) //nolint:wrapcheck // runnerimage names the failure
		})
	cmd.Flags().Bool("check", false, "write nothing; fail when a generated file differs")
	return cmd
}

func newRunnerRecipe(tools func(*cobra.Command) (image.Tools, error)) *cobra.Command {
	return runnerCommand(tools, "recipe", "Print the runner images' recipe",
		"recipe prints the SHA-256 of what builds the runner images, the value of their\n"+
			"io.infraweave.recipe label.",
		func(cmd *cobra.Command, _ *Config, t image.Tools) error {
			r, err := runnerimage.Recipe(t.Root)
			if err != nil {
				return err //nolint:wrapcheck // runnerimage names the failure
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), r)
			return err //nolint:wrapcheck // a failed write to standard output
		})
}

func newRunnerMatrix(tools func(*cobra.Command) (image.Tools, error)) *cobra.Command {
	return runnerCommand(tools, "matrix", "Print the runner images to build as a GitHub Actions matrix",
		"matrix prints {\"include\":[...]} on one line: each kind at its default version,\n"+
			"then each approved other version, with the keys kind, tag, id and version.",
		func(cmd *cobra.Command, _ *Config, t image.Tools) error {
			in, err := runnerimage.ReadInputs(t.Root)
			if err != nil {
				return err //nolint:wrapcheck // runnerimage names the failure
			}
			raw, err := json.Marshal(map[string][]runnerimage.Candidate{"include": in.Matrix()})
			if err != nil {
				return fmt.Errorf("%w: matrix: %w", runnerimage.ErrRunnerImage, err)
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), string(raw))
			return err //nolint:wrapcheck // a failed write to standard output
		})
}

func newRunnerValidateRevision(tools func(*cobra.Command) (image.Tools, error)) *cobra.Command {
	cmd := runnerCommand(tools, "validate-revision", "Refuse a changed recipe whose revision does not advance",
		"validate-revision fails when the runner images' recipe differs from the --base\n"+
			"revision's while versions.json's revision does not advance past the base's:\n"+
			"every release tag ends in the revision, and a released tag is immutable.",
		func(cmd *cobra.Command, c *Config, t image.Tools) error {
			base := c.Runner.ValidateRevision.Base
			if base == "" {
				return fmt.Errorf("%w: %w", ErrConfig, errNoBase)
			}
			return runnerimage.ValidateRevision(cmd.Context(), t, base) //nolint:wrapcheck // runnerimage names the failure
		})
	cmd.Flags().String("base", "", "the Git revision to compare with; required")
	return cmd
}

// upstream is where runner refresh reads releases: the public services,
// with the GitHub token the workflow passes as GH_TOKEN, which GitHub's
// GraphQL API needs. The token is a credential, not a setting.
func upstream() runnerimage.Upstream {
	return runnerimage.Upstream{Token: os.Getenv("GH_TOKEN")}
}

func newRunnerRefresh(tools func(*cobra.Command) (image.Tools, error)) *cobra.Command {
	cmd := runnerCommand(tools, "refresh", "Add the stable upstream releases since the last refresh to the runner inputs",
		"refresh reads the stable Terraform, OpenTofu, Terragrunt, Pulumi and ansible-core\n"+
			"releases published since deploy/images/upstream.json's boundary that it has not\n"+
			"seen, with their official checksums and, for ansible-core, the dependency lock\n"+
			"the base image resolves. The newest becomes its tool's default unless the default\n"+
			"is newer, and the others are built and released beside it. --rebuild also moves\n"+
			"the base to the newest Alpine release. Either advances the revision and renders\n"+
			"the pins; every lookup finishes before a file is written. It changes nothing\n"+
			"while images.lock.json records another recipe. --verify-upstreams changes no file:\n"+
			"it reads each tool's releases and refuses a default whose checksums differ.\n"+
			"GH_TOKEN is the GitHub token the release lookups need.",
		func(cmd *cobra.Command, c *Config, t image.Tools) error {
			if c.Runner.Refresh.VerifyUpstreams {
				return runnerimage.VerifyUpstreams(cmd.Context(), t, upstream(), t.Root) //nolint:wrapcheck // runnerimage names the failure
			}
			return runnerimage.Refresh(cmd.Context(), t, upstream(), t.Root, c.Runner.Refresh.Rebuild) //nolint:wrapcheck // runnerimage names the failure
		})
	cmd.Flags().Bool("rebuild", false, "also move the base to the newest Alpine release and advance the revision without a new tool release")
	cmd.Flags().Bool("verify-upstreams", false, "change no file; check the default versions against the official checksums")
	cmd.MarkFlagsMutuallyExclusive("rebuild", "verify-upstreams")
	return cmd
}

func newRunnerContract(tools func(*cobra.Command) (image.Tools, error)) *cobra.Command {
	cmd := runnerCommand(tools, "contract KIND REFERENCE", "Hold a runner image the daemon holds to its kind's contract",
		"contract runs the scripts of deploy/images/tests inside the runner image REFERENCE\n"+
			"of KIND for --platform, linux/amd64 or linux/arm64, which the Docker daemon holds:\n"+
			"a tag bake --load wrote or a repository@digest docker pull --platform fetched.\n"+
			"test-support must run as 1983:1983 in /mnt/workspace without a shell; Terraform\n"+
			"and OpenTofu plan and apply with their baked tool at --version, the catalogue's\n"+
			"default when empty, without a network; every other kind runs tests/contract.sh,\n"+
			"and the Ansible records of its check, apply and fail phases are checked.",
		func(cmd *cobra.Command, c *Config, t image.Tools) error {
			args := cmd.Flags().Args()
			return runnerimage.Contract(cmd.Context(), t, runnerimage.ContractSettings{ //nolint:wrapcheck // runnerimage names the failure
				Kind: args[0], Reference: args[1], Platform: c.Runner.Contract.Platform, Version: c.Runner.Contract.Version,
			})
		})
	cmd.Args = cobra.ExactArgs(2) //nolint:mnd // a kind and a reference
	cmd.Example = "  infraweave-image runner contract ansible infraweave.test/infraweave-runner-ansible:local --platform linux/arm64"
	cmd.Flags().String("platform", "", "the image's platform, linux/amd64 or linux/arm64; required")
	cmd.Flags().String("version", "", "the image's tool version; empty is deploy/images/versions.json's default")
	return cmd
}
