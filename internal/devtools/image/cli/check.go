package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
)

// smokeTargets are the targets smoke runs: each image and its -cover
// build.
var smokeTargets = []string{image.TargetServer, image.TargetServerCover, image.TargetWorker, image.TargetWorkerCover}

// verifyTargets are the targets verify checks: every published image,
// each release image and its -cover build.
var verifyTargets = []string{image.TargetServer, image.TargetServerCover, image.TargetWorker, image.TargetWorkerCover}

// oneOf returns an Args validator that takes TARGET REFERENCE with TARGET
// one of targets.
func oneOf(targets []string) cobra.PositionalArgs {
	return cobra.MatchAll(cobra.ExactArgs(2), func(_ *cobra.Command, args []string) error {
		if !slices.Contains(targets, args[0]) {
			return fmt.Errorf("%w: target %s is none of %s", ErrConfig, args[0], strings.Join(targets, ", "))
		}
		return nil
	})
}

// newSmoke returns smoke, which runs an image on what tools returns.
func newSmoke(tools func(*cobra.Command) (image.Tools, error)) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "smoke TARGET REFERENCE",
		Short: "Run an image and check its contract, its build and its FIPS mode",
		Long: "smoke runs REFERENCE, built from TARGET (server, server-cover, worker or\n" +
			"worker-cover), on --platform. It refuses the image unless its user, entrypoint and\n" +
			"ports are the target's, infraweave version reports --version, the revision and the\n" +
			"certified Go Cryptographic Module in FIPS 140-3 mode, and it starts: the worker's\n" +
			"controller prints its help; the server starts with only --config on a read-only\n" +
			"root file system against PostgreSQL, reports ready on the admin port, serves its\n" +
			"OAuth metadata on the API port and exits 0 on SIGTERM. It prints\n" +
			"\"<reference> (<platform>): infraweave <version>, Go Cryptographic Module <module>\".",
		Example: "  infraweave-image smoke server infraweave.test/infraweave:check-amd64 \\\n" +
			"    --platform linux/amd64 --version 0.0.0-check",
		Args: oneOf(smokeTargets),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := load(cmd)
			if err != nil {
				return err
			}
			t, err := tools(cmd)
			if err != nil {
				return err
			}
			s := c.Smoke
			s.Target, s.Reference = args[0], args[1]
			return image.Smoke(cmd.Context(), t, s) //nolint:wrapcheck // image names the failure
		},
	}
	f := cmd.Flags()
	f.String("platform", "", "the platform to run, linux/amd64 or linux/arm64; required")
	f.String("version", "", "the version the binary must report; required")
	f.String("revision", "", "the commit the binary must report; empty is the repository's HEAD")
	return cmd
}

// newVerify returns verify, which checks a pushed image on what tools
// returns.
func newVerify(tools func(*cobra.Command) (image.Tools, error)) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "verify TARGET REFERENCE",
		Short: "Check a pushed image's platforms, SBOM, provenance and anonymous pulls",
		Long: "verify checks REFERENCE, pushed from TARGET (server, server-cover, worker or\n" +
			"worker-cover): its index holds exactly linux/amd64 and linux/arm64, each with an\n" +
			"SPDX SBOM and SLSA provenance whose labels record the recipe of TARGET and\n" +
			"--binaries and the revision, and each platform pulls with an empty Docker\n" +
			"configuration.",
		Example: "  infraweave-image verify server ghcr.io/weaveplatform/infraweave@sha256:<digest> --binaries dist",
		Args:    oneOf(verifyTargets),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := load(cmd)
			if err != nil {
				return err
			}
			t, err := tools(cmd)
			if err != nil {
				return err
			}
			s := c.Verify
			s.Target, s.Reference = args[0], args[1]
			return image.Verify(cmd.Context(), t, s) //nolint:wrapcheck // image names the failure
		},
	}
	f := cmd.Flags()
	f.String("binaries", "", "the directory of the binaries the image holds and their SHA256SUMS; required")
	f.String("revision", "", "the commit the image was built from; empty is the repository's HEAD")
	return cmd
}

// newManifest returns manifest, whose subcommands write a release's
// worker-artifacts.json and server-image.json on what tools returns.
func newManifest(tools func(*cobra.Command) (image.Tools, error)) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "manifest",
		Short: "Write the contract of a published image",
		Long: "manifest writes what a release published, pinned by digest, as the JSON a\n" +
			"consumer reads: worker-artifacts.json or server-image.json. The image's platforms\n" +
			"come from its index in the registry.",
		Args: cobra.NoArgs,
	}
	worker := &cobra.Command{
		Use:   "worker",
		Short: "Write worker-artifacts.json",
		Long: "manifest worker writes the worker artifact contract to --out: the worker image\n" +
			"and its platforms, the chart's source, digest and SHA-256, the binaries'\n" +
			"SHA-256, the runner images deploy/images/images.lock.json pins, and the\n" +
			"identity that signs them.",
		Example: "  infraweave-image manifest worker --version 1.2.3 \\\n" +
			"    --image ghcr.io/weaveplatform/infraweave-worker@sha256:<digest> --binaries dist \\\n" +
			"    --chart-source oci://ghcr.io/weaveplatform/charts/infraweave-workers \\\n" +
			"    --chart-digest sha256:<digest> --chart-package charts/infraweave-workers-1.2.3.tgz \\\n" +
			"    --out worker-artifacts.json",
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
			return image.ManifestWorker(cmd.Context(), t, c.Manifest.Worker) //nolint:wrapcheck // image names the failure
		},
	}
	manifestFlags(worker)
	f := worker.Flags()
	f.String("chart-source", "", "the chart's OCI repository; required")
	f.String("chart-digest", "", "the digest helm push printed for the chart; required")
	f.String("chart-package", "", "the chart package pushed; required")
	server := &cobra.Command{
		Use:   "server",
		Short: "Write server-image.json",
		Long: "manifest server writes the server image contract to --out: the image a\n" +
			"deployment pins and its platforms, its user, entrypoint and ports, the binaries'\n" +
			"SHA-256, and the identity that signs it.",
		Example: "  infraweave-image manifest server --version 1.2.3 \\\n" +
			"    --image ghcr.io/weaveplatform/infraweave@sha256:<digest> --binaries dist --out server-image.json",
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
			return image.ManifestServer(cmd.Context(), t, c.Manifest.Server) //nolint:wrapcheck // image names the failure
		},
	}
	manifestFlags(server)
	cmd.AddCommand(worker, server)
	return cmd
}

// manifestFlags adds the flags both manifest subcommands take.
func manifestFlags(cmd *cobra.Command) {
	f := cmd.Flags()
	f.String("version", "", "the release's version; required")
	f.String("image", "", "the pushed image, repository@sha256:<digest>; required")
	f.String("binaries", "", "the directory of the binaries the image holds and their SHA256SUMS; required")
	f.String("out", "", "the file to write; required")
	f.String("revision", "", "the commit the release was built from; empty is the repository's HEAD")
	f.String("signer-ref", image.MainRef, "the ref of the run that signs the publication: main or a cloud-run branch")
}
