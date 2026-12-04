package dockerservices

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
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/scenario"
)

const (
	serverDockerfile = "deploy/infraweave-image/server.Dockerfile"
	imageBuildBound  = 20 * time.Minute
)

var (
	imageID  = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
	errImage = errors.New("covered server image")
)

func serverImageTag(owner string) string { return "infraweave.test/server:" + owner }

func (p *Platform) buildServerImage(ctx context.Context, r platform.Run) (string, error) {
	raw, err := p.DockerCommand(ctx, "info", "--format", "{{.Architecture}}")
	if err != nil {
		return "", fmt.Errorf("%w: daemon architecture: %w", errImage, err)
	}
	architecture := strings.TrimSpace(string(raw))
	arch := map[string]string{"x86_64": "amd64", "aarch64": "arm64"}[architecture]
	if arch == "" {
		return "", fmt.Errorf("%w: unsupported Docker architecture %q", errImage, architecture)
	}
	contextDir, err := os.MkdirTemp(r.Directory, "server-image-")
	if err != nil {
		return "", fmt.Errorf("%w: create build context: %w", errImage, err)
	}
	defer func() { _ = os.RemoveAll(contextDir) }()
	binary := filepath.Join(contextDir, "infraweave-linux-"+arch)
	env := append([]string(nil), p.environ()...)
	env = append(env, "GOWORK=off", "GOOS=linux", "GOARCH="+arch, "CGO_ENABLED=0", "GOFIPS140=certified")
	var output bytes.Buffer
	if err := command.Run(ctx, p.runner(), command.Spec{
		Path: "go", Dir: p.repository, Env: env,
		Args: []string{
			"build", "-trimpath", "-covermode=atomic", "-cover",
			"-coverpkg=" + scenario.Module + "/...", "-o", binary, "./cmd/infraweave",
		},
		Stdout: &output, Stderr: &output, Bound: imageBuildBound,
		Progress: r.Progress, Where: r.Suite.Name, Label: "build covered server",
	}); err != nil {
		return "", fmt.Errorf("%w: %w: %s", errImage, err, output.String())
	}
	output.Reset()
	var diagnostics bytes.Buffer
	if err := command.Run(ctx, p.runner(), command.Spec{
		Path: p.Docker, Args: []string{
			"build", "--quiet", "--platform", "linux/" + arch, "--build-arg", "TARGETARCH=" + arch,
			"--label", journal.OwnerLabel + "=" + r.Owner, "--tag", serverImageTag(r.Owner),
			"--file", filepath.Join(p.repository, filepath.FromSlash(serverDockerfile)), contextDir,
		},
		Stdout: &output, Stderr: &diagnostics, Bound: imageBuildBound,
		Progress: r.Progress, Where: r.Suite.Name, Label: "build covered server image",
	}); err != nil {
		return "", fmt.Errorf("%w: %w: %s", errImage, err, diagnostics.String())
	}
	digest := strings.TrimSpace(output.String())
	if !imageID.MatchString(digest) {
		return "", fmt.Errorf("%w: Docker did not return a content ID", errImage)
	}
	return digest, nil
}

func (p *Platform) removeServerImage(ctx context.Context, owner string) error {
	tag := serverImageTag(owner)
	images, err := p.DockerCommand(ctx, "image", "ls", "--quiet", "--filter", "reference="+tag,
		"--filter", "label="+journal.OwnerLabel+"="+owner)
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(images)) == 0 {
		return nil
	}
	_, err = p.DockerCommand(ctx, "image", "rm", tag)
	return err
}
