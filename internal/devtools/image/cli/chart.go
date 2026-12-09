package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
)

// newChart returns chart, which packages the worker chart on what tools
// returns.
func newChart(tools func(*cobra.Command) (image.Tools, error)) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "chart",
		Short: "Package the worker chart with its controller image pinned to a digest",
		Long: "chart packages deploy/helm/infraweave-workers as infraweave-workers-<version>.tgz\n" +
			"in --out, with version and appVersion --version and controller.image set to\n" +
			"--image, which names a repository and a sha256 digest. It packages a copy, so\n" +
			"the repository's values.yaml keeps an empty digest. It prints the package's path.",
		Example: "  infraweave-image chart --version 1.2.3 --image ghcr.io/weaveplatform/infraweave-worker@sha256:<digest> --out charts",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := load(cmd)
			if err != nil {
				return err
			}
			t, err := tools(cmd)
			if err != nil {
				return err
			}
			path, err := image.Chart(cmd.Context(), t, c.Chart)
			if err != nil {
				return err //nolint:wrapcheck // image names the failure
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), path)
			return err //nolint:wrapcheck // a write to standard output
		},
	}
	f := cmd.Flags()
	f.String("version", "", "the chart's version and appVersion; required")
	f.String("image", "", "the worker image, repository@sha256:<digest>; required")
	f.String("out", "", "the directory to write the package to; required")
	return cmd
}
