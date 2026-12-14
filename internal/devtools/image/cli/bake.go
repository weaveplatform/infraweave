package cli

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/devtools/image/runnerimage"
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
			"binaries infraweave-image binaries wrote, and the runner images (runner-<kind>;\n" +
			"runner) once their generated pins are current, with the revision and each\n" +
			"image's recipe as labels. --runner-version builds the one runner target named\n" +
			"at an approved other tool version. --load loads the one --platform into the Docker daemon and\n" +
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
			s := c.Bake.BakeSettings
			s.Targets = args
			cleanup, err := prepareRunners(t.Root, &s, c.Bake.RunnerVersion)
			if err != nil {
				return err
			}
			defer cleanup()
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
	f.String("runner-version", "", "the tool version of the one runner target named, an approved version of deploy/images/versions.json; empty is its default")
	cmd.MarkFlagsMutuallyExclusive("load", "push")
	cmd.MarkFlagsOneRequired("load", "push")
	return cmd
}

// errRunnerVersion is returned for a --runner-version without exactly one
// runner target to build at it.
var errRunnerVersion = errors.New("--runner-version needs exactly one runner-<kind> target")

// prepareRunners readies s to build the runner targets it names: it
// refuses Dockerfiles or pins that differ from what runner generate
// writes, since the images would not be the reviewed ones, sets their
// recipe, and builds a runner target at version from a rendered copy of
// its directory. cleanup removes that copy.
func prepareRunners(root string, s *image.BakeSettings, version string) (cleanup func(), err error) {
	cleanup = func() {}
	if version != "" && (len(s.Targets) != 1 || !strings.HasPrefix(s.Targets[0], image.RunnerPrefix)) {
		return cleanup, fmt.Errorf("%w: %w; targets %s", ErrConfig, errRunnerVersion, strings.Join(s.Targets, " "))
	}
	if !slices.ContainsFunc(s.Targets, runnerTarget) {
		return cleanup, nil
	}
	if err := runnerimage.Generate(root, true); err != nil {
		return cleanup, err //nolint:wrapcheck // runnerimage names the failure
	}
	if s.RunnerRecipe, err = runnerimage.Recipe(root); err != nil {
		return cleanup, err //nolint:wrapcheck // runnerimage names the failure
	}
	if version == "" {
		return cleanup, nil
	}
	in, err := runnerimage.ReadInputs(root)
	if err != nil {
		return cleanup, err //nolint:wrapcheck // runnerimage names the failure
	}
	target := s.Targets[0]
	dir, cleanup, err := runnerimage.CohortContext(root, strings.TrimPrefix(target, image.RunnerPrefix), version, in)
	if err != nil || dir == "" {
		return cleanup, err //nolint:wrapcheck // runnerimage names the failure
	}
	s.Contexts = map[string]string{target: dir}
	return cleanup, nil
}

// runnerTarget reports whether target is a runner image's or their group.
func runnerTarget(target string) bool {
	return target == "runner" || strings.HasPrefix(target, image.RunnerPrefix)
}
