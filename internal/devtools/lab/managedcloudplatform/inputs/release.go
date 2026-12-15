package inputs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
)

// ErrRelease is returned for release pins a run must not start from.
var ErrRelease = errors.New("release pins")

// ArtifactKeys are the worker-artifacts.json fields the worker pool
// deployment's artifacts variable takes; the file's other fields never
// reach a stage.
var ArtifactKeys = []string{"revision", "controller_image", "bootstrap_image", "runner_images", "chart"}

var (
	// digestReference is an image reference pinned by its digest.
	digestReference = regexp.MustCompile(`^[^@\s]+@sha256:[0-9a-f]{64}$`)
	commit          = regexp.MustCompile(`^[0-9a-f]{40}$`)
	chartSource     = regexp.MustCompile(`^oci://\S+$`)
	chartDigest     = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	chartSHA256     = regexp.MustCompile(`^(sha256:)?[0-9a-f]{64}$`)
)

// Release is what one run pins afresh: the checkout's commit, the
// published worker artifacts and the server image.
type Release struct {
	// ModuleRevision is the checkout's HEAD, the worker module revision the
	// pool deployment applies.
	ModuleRevision string
	// ServerImage is the server image reference, pinned by digest.
	ServerImage string
	artifacts   map[string]json.RawMessage
}

// Artifacts returns exactly the ArtifactKeys of worker-artifacts.json.
func (r Release) Artifacts() map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(ArtifactKeys))
	for _, k := range ArtifactKeys {
		out[k] = r.artifacts[k]
	}
	return out
}

// workerArtifacts is worker-artifacts.json as worker-artifacts.yml
// publishes it, less the fields no stage reads.
type workerArtifacts struct {
	Schema          *int              `json:"schema"`
	Kind            string            `json:"kind"`
	Revision        string            `json:"revision"`
	ControllerImage string            `json:"controller_image"` //nolint:tagliatelle // the published file's field
	BootstrapImage  string            `json:"bootstrap_image"`  //nolint:tagliatelle // the published file's field
	RunnerImages    map[string]string `json:"runner_images"`    //nolint:tagliatelle // the published file's field
	Chart           *struct {
		Source  string `json:"source"`
		Version string `json:"version"`
		Digest  string `json:"digest"`
		SHA256  string `json:"sha256"`
	} `json:"chart"`
}

// ReadRelease reads the pins of a run from the checkout at root: its HEAD
// through l, the worker-artifacts.json at artifactsPath, and serverImage.
// It reports every problem it finds together.
func ReadRelease(ctx context.Context, l acceptancerun.Lab, root, artifactsPath, serverImage string) (Release, error) {
	var problems []string
	add := func(format string, args ...any) {
		problems = append(problems, fmt.Sprintf(format, args...))
	}
	r := Release{ServerImage: serverImage}
	switch raw, err := os.ReadFile(artifactsPath); { //nolint:gosec // the operator names the published file
	case artifactsPath == "":
		add("no --worker-artifacts worker-artifacts.json was supplied")
	case err != nil:
		add("--worker-artifacts is not a readable worker-artifacts.json")
	default:
		problems = append(problems, readArtifacts(raw, &r)...)
	}
	switch {
	case serverImage == "":
		add("no --server-image was supplied")
	case !digestReference.MatchString(serverImage):
		add("--server-image must be a server image reference pinned by @sha256")
	}
	head, _, err := l.Revision(ctx, root)
	switch {
	case err != nil:
		add("the checkout's HEAD commit could not be read: %v", err)
	case !commit.MatchString(head):
		add("the checkout's HEAD is not a commit")
	default:
		r.ModuleRevision = head
	}
	if len(problems) > 0 {
		return Release{}, fmt.Errorf("%w: %s", ErrRelease, strings.Join(problems, "\n"))
	}
	return r, nil
}

// readArtifacts checks worker-artifacts.json and keeps its ArtifactKeys in
// r, returning each problem it finds.
func readArtifacts(raw []byte, r *Release) []string {
	var problems []string
	add := func(format string, args ...any) {
		problems = append(problems, fmt.Sprintf(format, args...))
	}
	var a workerArtifacts
	if err := json.Unmarshal(raw, &a); err != nil || json.Unmarshal(raw, &r.artifacts) != nil {
		return []string{"--worker-artifacts is not a readable worker-artifacts.json"}
	}
	if a.Schema == nil || *a.Schema != 1 || a.Kind != "worker-artifacts" {
		add("--worker-artifacts is not a worker-artifacts.json of schema 1")
	}
	if !commit.MatchString(a.Revision) {
		add("worker-artifacts.json revision is missing or not a commit")
	}
	if len(a.RunnerImages) == 0 {
		add("worker-artifacts.json runner_images are missing")
	}
	images := map[string]string{"controller_image": a.ControllerImage, "bootstrap_image": a.BootstrapImage}
	for name, image := range a.RunnerImages {
		images["runner_images."+name] = image
	}
	for _, name := range slices.Sorted(maps.Keys(images)) {
		if !digestReference.MatchString(images[name]) {
			add("worker-artifacts.json %s must be an image reference pinned by @sha256", name)
		}
	}
	if a.Chart == nil {
		add("worker-artifacts.json chart must have exactly source, version, digest and sha256")
		return problems
	}
	var chart map[string]json.RawMessage
	if json.Unmarshal(r.artifacts["chart"], &chart) != nil || !slices.Equal(slices.Sorted(maps.Keys(chart)), []string{"digest", "sha256", "source", "version"}) {
		add("worker-artifacts.json chart must have exactly source, version, digest and sha256")
	}
	if !chartSource.MatchString(a.Chart.Source) {
		add("worker-artifacts.json chart source must be an oci:// reference")
	}
	if a.Chart.Version == "" {
		add("worker-artifacts.json chart version is missing")
	}
	if !chartDigest.MatchString(a.Chart.Digest) {
		add("worker-artifacts.json chart digest must be sha256:<64 hex>")
	}
	if !chartSHA256.MatchString(a.Chart.SHA256) {
		add("worker-artifacts.json chart sha256 must be 64 hex, optionally after sha256:")
	}
	return problems
}
