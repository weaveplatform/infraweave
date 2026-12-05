package cloudplatform

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
)

const publishedLimit = 1 << 20

var (
	imageDigest  = regexp.MustCompile(`^[^@\s]+@sha256:[0-9a-f]{64}$`)
	manifestHash = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	packageHash  = regexp.MustCompile(`^(sha256:)?[0-9a-f]{64}$`)
	chartOrigin  = regexp.MustCompile(`^oci://[^\s]+$`)
)

type chartArtifact struct {
	Source  string `json:"source"`
	Version string `json:"version"`
	Digest  string `json:"digest"`
	SHA256  string `json:"sha256"`
}

type workerArtifacts struct {
	Revision        string            `json:"revision"`
	ControllerImage string            `json:"controller_image"` //nolint:tagliatelle // published contract and Terraform input
	BootstrapImage  string            `json:"bootstrap_image"`  //nolint:tagliatelle // published contract and Terraform input
	RunnerImages    map[string]string `json:"runner_images"`    //nolint:tagliatelle // published contract and Terraform input
	Chart           chartArtifact     `json:"chart"`
}

type published struct {
	Schema   int    `json:"schema"`
	Kind     string `json:"kind"`
	Coverage bool   `json:"coverage"`
	workerArtifacts
	Image string `json:"image"`
}

// Release contains the published image and worker artifacts pinned for one
// run. The module revision still identifies the run's actual checkout.
type Release struct {
	moduleRevision string
	image          string
	worker         workerArtifacts
	coverage       bool
}

// ReadRelease validates the manifests from the selected publishing runs.
// Downloading the manifests from those workflows is the caller's job.
func ReadRelease(moduleRevision, workersPath, serverPath string) (Release, error) {
	if !commit.MatchString(moduleRevision) {
		return Release{}, fmt.Errorf("%w: release inputs need the full checkout revision", ErrInputs)
	}
	workers, err := readPublished(workersPath, "worker-artifacts")
	if err != nil {
		return Release{}, err
	}
	server, err := readPublished(serverPath, "server-image")
	if err != nil {
		return Release{}, err
	}
	a := workers.workerArtifacts
	if !serverImage.MatchString(server.Image) {
		return Release{}, fmt.Errorf("%w: server-image must name the published infraweave image by digest", ErrInputs)
	}
	if !imageDigest.MatchString(a.ControllerImage) || !imageDigest.MatchString(a.BootstrapImage) || len(a.RunnerImages) == 0 {
		return Release{}, fmt.Errorf("%w: worker-artifacts must pin the controller, bootstrap and runner images", ErrInputs)
	}
	for name, image := range a.RunnerImages {
		if name == "" || !imageDigest.MatchString(image) {
			return Release{}, fmt.Errorf("%w: worker-artifacts has an invalid runner image", ErrInputs)
		}
	}
	if !chartOrigin.MatchString(a.Chart.Source) || strings.TrimSpace(a.Chart.Version) == "" ||
		!manifestHash.MatchString(a.Chart.Digest) || !packageHash.MatchString(a.Chart.SHA256) {
		return Release{}, fmt.Errorf("%w: worker-artifacts must pin an OCI chart manifest and package", ErrInputs)
	}
	coverage := workers.Coverage && server.Coverage
	if coverage && (workers.Revision != moduleRevision || server.Revision != moduleRevision) {
		return Release{}, fmt.Errorf("%w: coverage preview revisions must match the run checkout", ErrInputs)
	}
	return Release{moduleRevision: moduleRevision, image: server.Image, worker: a, coverage: coverage}, nil
}

func readPublished(path, kind string) (published, error) {
	var value published
	file, err := os.Open(path) //nolint:gosec // the caller supplies a public artifact manifest path
	if err != nil {
		return value, fmt.Errorf("%w: cannot read the %s manifest", ErrInputs, kind)
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, publishedLimit+1))
	if err != nil || len(raw) > publishedLimit || jsonv2.Unmarshal(raw, &value) != nil ||
		value.Schema != 1 || value.Kind != kind || !commit.MatchString(value.Revision) {
		return published{}, fmt.Errorf("%w: %s needs a valid manifest of schema 1 and a full revision", ErrInputs, kind)
	}
	return value, nil
}

func (release Release) workerInputs(in Variables, hostOrigin, account, space string) (Variables, error) {
	if !httpsOrigin(hostOrigin) || account == "" || space == "" || release.moduleRevision == "" {
		return nil, fmt.Errorf("%w: a worker deployment needs the onboarded account, space and release", ErrStage)
	}
	values := make(Variables, len(in)+3)
	for key, value := range in {
		values[key] = value
	}
	var pools []map[string]json.RawMessage
	if jsonv2.Unmarshal(values["pools"], &pools) != nil || len(pools) == 0 || slices.ContainsFunc(pools, func(pool map[string]json.RawMessage) bool { return pool == nil }) {
		return nil, fmt.Errorf("%w: worker deployment inputs need pools", ErrInputs)
	}
	for _, pool := range pools {
		var mode string
		if json.Unmarshal(pool["mode"], &mode) == nil && mode == "Managed" {
			pool["account"], _ = json.Marshal(account)
			pool["space"], _ = json.Marshal(space)
		}
	}
	server := map[string]any{"endpoint": hostOrigin, "tls": map[string]bool{"system_roots": true}}
	for key, value := range map[string]any{
		"pools": pools, "server": server, "module_revision": release.moduleRevision, "artifacts": release.worker,
	} {
		raw, err := json.Marshal(value)
		if err != nil {
			return nil, fmt.Errorf("encode worker deployment input %s: %w", key, err)
		}
		values[key] = raw
	}
	return values, nil
}
