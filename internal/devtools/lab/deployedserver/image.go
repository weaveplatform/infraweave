package deployedserver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
)

// Module is the module the covered build instruments, every package of it
// the server links, its main package included.
const Module = "github.com/weaveplatform/infraweave"

// Dockerfile is the server image's recipe, relative to the repository:
// the released image's, so the suite runs what a deployment runs.
const Dockerfile = "deploy/infraweave-image/server.Dockerfile"

// ImageRepository is the repository of a run's image, tagged with the
// run's owner; nothing is pulled from it.
const ImageRepository = "infraweave.test/server"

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

// build builds the server image for the daemon's architecture from the
// repository with coverage, labelled with the run's owner, and returns its
// ID. The binary is the release build's, certified FIPS module and all,
// with -cover over every package of the module; it leaves the build
// context, which then holds nothing, as soon as the image holds it.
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
	binary := filepath.Join(buildContext, "infraweave-linux-"+arch)
	env := append(s.Environ(), "GOWORK=off", "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+arch, "GOFIPS140=certified")
	var log bytes.Buffer
	if err := command.Run(ctx, s.Runner, command.Spec{
		Path: s.Go, Dir: s.Root, Env: env, Stdout: &log, Stderr: &log, Bound: goBuildBound,
		Label: "covered server build", Progress: r.Progress, Where: r.Suite.ID(),
		Args: []string{
			"build", "-trimpath", "-cover", "-covermode=atomic", "-coverpkg=" + Module + "/...",
			"-o", binary, "./cmd/infraweave",
		},
	}); err != nil {
		return "", fmt.Errorf("%w: %w: %s", ErrImage, err, tail(log.String()))
	}
	iid := filepath.Join(dir, "image.id")
	if _, err := s.dockerBound(ctx, dockerBuildBound, "build", "--quiet", "--platform", "linux/"+arch,
		"--build-arg", "TARGETARCH="+arch, "--label", journal.OwnerLabel+"="+r.Owner,
		"--tag", ImageRepository+":"+r.Owner, "--iidfile", iid,
		"--file", filepath.Join(s.Root, Dockerfile), buildContext); err != nil {
		return "", err
	}
	raw, err := os.ReadFile(iid) //nolint:gosec // the run's own file
	if err != nil {
		return "", fmt.Errorf("%w: image ID: %w", ErrImage, err)
	}
	id := strings.TrimSpace(string(raw))
	if !imageID.MatchString(id) {
		return "", fmt.Errorf("%w: docker build wrote no image ID", ErrImage)
	}
	return id, nil
}

// tail is the end of a build's output, which names its failure.
func tail(s string) string {
	const keep = 4 << 10
	if len(s) > keep {
		return "..." + s[len(s)-keep:]
	}
	return s
}
