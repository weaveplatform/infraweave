package runnerimage

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
)

// The runner images' locations, relative to the repository root, and the
// repository every runner image is pushed to with its kind appended.
const (
	Directory = "deploy/images"
	Registry  = "ghcr.io/weaveplatform/infraweave-runner-"
	Generated = "internal/platform/runnerimages/images.gen.go"
)

// Kinds are the runner images, in the order every list and the generated
// constants keep.
var Kinds = []string{"terraform", "opentofu", "pulumi", "ansible", "test-support"}

// testSupport is the one kind without a tool: its tag is the revision.
const testSupport = "test-support"

// terragrunt is a tool of versions.json that is installed into the
// Terraform-family images, not an image of its own.
const terragrunt = "terragrunt"

// ErrRunnerImage is returned for inputs, locks and generated files the
// runner images cannot be built or pinned from.
var ErrRunnerImage = errors.New("runner image")

// Tool is one tool version of versions.json: the version, the SHA-256 of
// each release file it is installed from, and the version before it.
type Tool struct {
	Version  string            `json:"version"`
	SHA256   map[string]string `json:"sha256,omitempty"`
	Previous *Tool             `json:"previous,omitempty"`
}

// Inputs are versions.json: the schema, the revision every tag ends in,
// the pinned base image, each tool's default version, and the approved
// other versions of each kind.
type Inputs struct {
	Schema   int               `json:"schema"`
	Revision int               `json:"revision"`
	Base     string            `json:"base"`
	Tools    map[string]Tool   `json:"tools"`
	Cohorts  map[string][]Tool `json:"cohorts"`
}

var (
	pinnedBase    = regexp.MustCompile(`^alpine:[0-9.]+@sha256:[0-9a-f]{64}$`)
	stableVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
	sha256Hex     = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

// ReadInputs reads root/deploy/images/versions.json, refusing a schema
// other than 1, a revision below 1, a base not pinned by version and
// digest, a tool version that is not a stable release and a checksum that
// is not a SHA-256.
func ReadInputs(root string) (Inputs, error) {
	path := filepath.Join(root, filepath.FromSlash(Directory), "versions.json")
	raw, err := os.ReadFile(path) //nolint:gosec // the repository's versions.json
	if err != nil {
		return Inputs{}, fmt.Errorf("%w: %w", ErrRunnerImage, err)
	}
	var in Inputs
	if err := json.Unmarshal(raw, &in); err != nil {
		return Inputs{}, fmt.Errorf("%w: %s: %w", ErrRunnerImage, path, err)
	}
	if in.Schema != 1 || in.Revision < 1 {
		return Inputs{}, fmt.Errorf("%w: unsupported input schema or revision", ErrRunnerImage)
	}
	if !pinnedBase.MatchString(in.Base) {
		return Inputs{}, fmt.Errorf("%w: base must have a version and digest", ErrRunnerImage)
	}
	for _, name := range slices.Sorted(maps.Keys(in.Tools)) {
		tool := in.Tools[name]
		if !stableVersion.MatchString(tool.Version) {
			return Inputs{}, fmt.Errorf("%w: %s: not a stable version", ErrRunnerImage, name)
		}
		for _, digest := range tool.SHA256 {
			if !sha256Hex.MatchString(digest) {
				return Inputs{}, fmt.Errorf("%w: %s: invalid SHA-256", ErrRunnerImage, name)
			}
		}
	}
	return in, nil
}

// Tag is the release tag of kind built at version, the kind's default
// version when empty: r<revision> for test-support, which has no tool,
// and <version>-r<revision> for the others.
func (in Inputs) Tag(kind, version string) string {
	revision := "r" + strconv.Itoa(in.Revision)
	if kind == testSupport {
		return revision
	}
	if version == "" {
		version = in.Tools[kind].Version
	}
	return version + "-" + revision
}

// Candidate is one image a build matrix builds: the kind, its release
// tag, an ID unique in the matrix, and the tool version, empty for
// test-support.
type Candidate struct {
	Kind    string `json:"kind"`
	Tag     string `json:"tag"`
	ID      string `json:"id"`
	Version string `json:"version"`
}

// Matrix is every image to build: each kind at its default version, in
// Kinds order with the kind as ID, then each approved other version,
// kinds in sorted order, with <kind>-<version> as ID. Terragrunt's
// versions build no image.
func (in Inputs) Matrix() []Candidate {
	candidates := make([]Candidate, 0, len(Kinds))
	for _, kind := range Kinds {
		candidates = append(candidates, Candidate{Kind: kind, Tag: in.Tag(kind, ""), ID: kind, Version: in.Tools[kind].Version})
	}
	for _, kind := range slices.Sorted(maps.Keys(in.Cohorts)) {
		if kind == terragrunt {
			continue
		}
		for _, entry := range in.Cohorts[kind] {
			candidates = append(candidates, Candidate{
				Kind: kind, Tag: in.Tag(kind, entry.Version), ID: kind + "-" + entry.Version, Version: entry.Version,
			})
		}
	}
	return candidates
}
