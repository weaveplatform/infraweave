package image

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	// ChartDirectory is the worker chart, relative to the repository root.
	ChartDirectory = "deploy/helm/infraweave-workers"

	// valuesImage is the block of the chart's values.yaml that PinValues
	// rewrites; a values.yaml that no longer holds it exactly once is
	// refused, so a moved block cannot ship an unpinned chart.
	valuesImage = "  image:\n    repository: ghcr.io/weaveplatform/infraweave-worker\n    digest: \"\"\n"
)

// chartBound is how long helm package may run.
const chartBound = 5 * time.Minute

// digestPattern is a sha256 image digest.
var digestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// splitReference splits an image reference at its first @ into the
// repository and the digest, and refuses a reference without a sha256
// digest: a tag moves, so a chart that names one ships a different image
// over time.
func splitReference(reference string) (repository, digest string, err error) {
	repository, digest, _ = strings.Cut(reference, "@")
	if !digestPattern.MatchString(digest) {
		return "", "", fmt.Errorf("%w: the chart's image must be pinned by digest: %s", ErrImage, reference)
	}
	return repository, digest, nil
}

// PinValues returns the text of the chart's values.yaml with the controller
// image pinned to reference, a repository and a digest. It replaces the
// block as text, since re-encoding the YAML would drop its comments and
// reorder it.
func PinValues(text, reference string) (string, error) {
	repository, digest, err := splitReference(reference)
	if err != nil {
		return "", err
	}
	if strings.Count(text, valuesImage) != 1 {
		return "", fmt.Errorf("%w: values.yaml no longer holds the controller image block the chart command pins", ErrImage)
	}
	pinned := "  image:\n    repository: " + repository + "\n    digest: \"" + digest + "\"\n"
	return strings.Replace(text, valuesImage, pinned, 1), nil
}

// ChartSettings are what Chart packages. The keys are the chart command's
// flags.
type ChartSettings struct {
	// Version is the chart's version and appVersion.
	Version string `mapstructure:"version"`
	// Image is the worker image, pinned by digest: repository@sha256:...
	Image string `mapstructure:"image"`
	// Out is the directory to write the package to, created when missing;
	// relative to the repository root or absolute.
	Out string `mapstructure:"out"`
}

// Chart packages the worker chart with its controller image pinned to
// s.Image and returns the path of infraweave-workers-<version>.tgz in
// s.Out. It packages a copy, so the repository's values.yaml keeps an
// empty digest.
func Chart(ctx context.Context, t Tools, s ChartSettings) (string, error) {
	if s.Version == "" || s.Image == "" || s.Out == "" {
		return "", fmt.Errorf("%w: --version, --image and --out need a value", ErrImage)
	}
	if _, _, err := splitReference(s.Image); err != nil {
		return "", err
	}
	out := s.Out
	if !filepath.IsAbs(out) {
		out = filepath.Join(t.Root, out)
	}
	if err := os.MkdirAll(out, 0o750); err != nil {
		return "", fmt.Errorf("%w: %w", ErrImage, err)
	}
	work, err := os.MkdirTemp("", "infraweave-workers-chart-")
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrImage, err)
	}
	defer func() { _ = os.RemoveAll(work) }()
	copyDir := filepath.Join(work, "infraweave-workers")
	if err := os.CopyFS(copyDir, os.DirFS(filepath.Join(t.Root, filepath.FromSlash(ChartDirectory)))); err != nil {
		return "", fmt.Errorf("%w: copy the chart: %w", ErrImage, err)
	}
	values := filepath.Join(copyDir, "values.yaml")
	text, err := os.ReadFile(values) //nolint:gosec // the copy just made
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrImage, err)
	}
	pinned, err := PinValues(string(text), s.Image)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(values, []byte(pinned), 0o600); err != nil { //nolint:gosec // the copy in a directory just made
		return "", fmt.Errorf("%w: %w", ErrImage, err)
	}
	printed, err := t.output(ctx, chartBound, t.Helm, nil,
		"package", copyDir, "--version", s.Version, "--app-version", s.Version, "--destination", out)
	if err != nil {
		return "", err
	}
	// Standard output carries only the path, so helm's own line goes to
	// standard error.
	if t.Stderr != nil {
		_, _ = t.Stderr.Write(printed)
	}
	return filepath.Join(out, "infraweave-workers-"+s.Version+".tgz"), nil
}
