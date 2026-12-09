package cli

import (
	"encoding/json"
	"errors"
	"fmt"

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
		Short: "Generate, hash and list the runner images of deploy/images",
		Long: "runner works on the runner images the bake file's runner-<kind> targets build\n" +
			"from deploy/images, pinned by deploy/images/versions.json.",
		Args: cobra.NoArgs,
	}
	cmd.AddCommand(newRunnerGenerate(tools), newRunnerRecipe(tools), newRunnerMatrix(tools), newRunnerValidateRevision(tools))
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
