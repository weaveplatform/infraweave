package deployedserver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
)

// ImageRegistry is the registry of a run's image, which is tagged with
// the run's owner; nothing is pushed to or pulled from it.
const ImageRegistry = "infraweave.test"

// RunVersion is the version the run's binary reports.
const RunVersion = "0.0.0-test"

// The bounds of the image's builds.
const (
	goBuildBound     = 20 * time.Minute
	dockerBuildBound = 10 * time.Minute
)

// ErrImage is returned when the server's image cannot be built.
var ErrImage = errors.New("server image")

var imageID = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// architectures maps what the Docker daemon reports to Go's names.
var architectures = map[string]string{"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64"}

// build builds the server-cover target of the bake file for the daemon's
// architecture, labelled with the run's owner, and returns the image's ID.
// The binary is the release build's with -cover over every package of the
// module; it leaves the build context, which then holds nothing, as soon as
// the image holds it.
func (s *Server) build(ctx context.Context, r testinfrastructure.Run, dir string) (string, error) {
	out, err := s.docker(ctx, "info", "--format", "{{.Architecture}}")
	if err != nil {
		return "", err
	}
	arch := architectures[strings.TrimSpace(string(out))]
	if arch == "" {
		return "", fmt.Errorf("%w: the Docker daemon's architecture %q is neither amd64 nor arm64", ErrImage, strings.TrimSpace(string(out)))
	}
	buildContext := filepath.Join(dir, "image")
	if err := os.Mkdir(buildContext, 0o700); err != nil {
		return "", fmt.Errorf("%w: build context: %w", ErrImage, err)
	}
	defer func() { _ = os.RemoveAll(buildContext) }()
	tools := image.Tools{
		Root: s.Root, Runner: s.Runner, Docker: s.Docker, Go: s.Go, Git: "git", Environ: s.Environ,
		Stdout: io.Discard, Stderr: io.Discard, Progress: r.Progress, Where: r.Suite.ID(),
	}
	platform := "linux/" + arch
	if err := image.Binaries(ctx, tools, image.BinariesSettings{
		Version: RunVersion, Out: buildContext, Platforms: []string{platform}, Cover: true, Bound: goBuildBound,
	}); err != nil {
		return "", fmt.Errorf("%w: %w", ErrImage, err)
	}
	// The bake reads the release binaries' directory too, though only the
	// -cover target is built; it is the one directory.
	images, err := image.Bake(ctx, tools, image.BakeSettings{
		Targets: []string{image.TargetServerCover}, Version: RunVersion, Tag: r.Owner, Registry: ImageRegistry,
		Binaries: buildContext, CoverBinaries: buildContext, Platform: platform, Load: true,
		Labels: map[string]string{journal.OwnerLabel: r.Owner}, Bound: dockerBuildBound,
	})
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrImage, err)
	}
	id := images.Images[image.TargetServerCover]
	if !imageID.MatchString(id) {
		return "", fmt.Errorf("%w: the bake wrote no image ID", ErrImage)
	}
	return id, nil
}

// tail is the end of a command's output, which names its failure.
func tail(s string) string {
	const keep = 4 << 10
	if len(s) > keep {
		return "..." + s[len(s)-keep:]
	}
	return s
}
