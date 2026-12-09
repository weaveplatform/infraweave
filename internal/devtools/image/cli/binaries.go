package cli

import (
	"time"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
)

// binariesBound is how long one go build may run by default.
const binariesBound = 20 * time.Minute

// newBinaries returns binaries, which builds the infraweave binaries on
// what tools returns.
func newBinaries(tools func(*cobra.Command) (image.Tools, error)) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "binaries",
		Short: "Build the certified FIPS infraweave binaries and their SHA256SUMS",
		Long: "binaries builds infraweave for each platform into --out as release builds are:\n" +
			"static, trimmed, with the certified FIPS 140-3 module, stamped with --version,\n" +
			"the commit and the commit's time in UTC, so one commit builds the same bytes.\n" +
			"It writes infraweave-linux-<arch> and SHA256SUMS. --cover instruments every\n" +
			"package of the module for coverage, as the -cover bake targets take it.",
		Example: "  # Build the release binaries\n" +
			"  infraweave-image binaries --version 1.2.3 --out dist\n\n" +
			"  # Build the coverage-instrumented amd64 binary\n" +
			"  infraweave-image binaries --version 0.0.0-check --out dist-cover --platform linux/amd64 --cover",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := load(cmd)
			if err != nil {
				return err
			}
			t, err := tools(cmd)
			if err != nil {
				return err
			}
			return image.Binaries(cmd.Context(), t, c.Binaries) //nolint:wrapcheck // image names the failure
		},
	}
	f := cmd.Flags()
	f.String("version", "", "the version to stamp as buildinfo.version; required")
	f.String("out", "", "the directory to write the binaries and SHA256SUMS to; required")
	f.StringSlice("platform", nil, "a platform to build, linux/amd64 or linux/arm64; repeatable; empty is every platform")
	f.Bool("cover", false, "instrument every package of the module for coverage")
	f.Duration("bound", binariesBound, "how long each go build may run")
	return cmd
}
