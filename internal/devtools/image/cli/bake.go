package cli

import (
	"time"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
)

// buildBound is how long a bake may run by default: both platforms of
// every image, arm64 under QEMU, with room to spare.
const buildBound = 60 * time.Minute

// newBake returns bake, which builds the named targets on what tools
// returns.
func newBake(tools func(*cobra.Command) (image.Tools, error)) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "bake TARGET...",
		Short: "Build bake targets, loading one platform into the daemon or pushing every platform",
		Long: "bake builds the targets or groups of deploy/docker-bake.hcl named as arguments\n" +
			"(server, server-cover, worker, worker-cover; default and cover) from the\n" +
			"binaries infraweave-image binaries wrote, with the revision and each image's\n" +
			"recipe as labels. --load loads the one --platform into the Docker daemon and\n" +
			"records each image's ID; --push pushes every platform with max-mode provenance\n" +
			"and an SBOM and records each repository pinned by its index digest. --images-file\n" +
			"writes that record as images.json.",
		Example: "  # Build the worker image for amd64 into the daemon\n" +
			"  infraweave-image bake worker --registry infraweave.test --tag check-amd64 \\\n" +
			"    --version 0.0.0-check --platform linux/amd64 --load\n\n" +
			"  # Publish the server image and record its digest\n" +
			"  infraweave-image bake server --version 1.2.3 --push --images-file images.json",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := load(cmd)
			if err != nil {
				return err
			}
			t, err := tools(cmd)
			if err != nil {
				return err
			}
			s := c.Bake
			s.Targets = args
			_, err = image.Bake(cmd.Context(), t, s)
			return err //nolint:wrapcheck // image names the failure
		},
	}
	f := cmd.Flags()
	f.String("version", "0.0.0-dev", "the images' org.opencontainers.image.version label")
	f.String("tag", "", "the images' tag; empty is --version")
	f.String("registry", "", "the registry and namespace of the images; empty is the bake file's, ghcr.io/weaveplatform")
	f.String("binaries", "dist", "the directory of the release binaries and their SHA256SUMS")
	f.String("cover-binaries", "dist-cover", "the directory of the -cover binaries and their SHA256SUMS")
	f.String("platform", "", "the one platform to build, linux/amd64 or linux/arm64; empty is every platform")
	f.Bool("load", false, "load the images into the Docker daemon; needs --platform")
	f.Bool("push", false, "push the images with provenance and an SBOM")
	f.StringToString("label", nil, "a label to add to every image, key=value; repeatable")
	f.String("images-file", "", "where to write images.json")
	f.Duration("bound", buildBound, "how long the build may run")
	cmd.MarkFlagsMutuallyExclusive("load", "push")
	cmd.MarkFlagsOneRequired("load", "push")
	return cmd
}
