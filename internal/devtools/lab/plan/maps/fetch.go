package maps

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"strings"
)

// ArtifactPrefix names the GitHub Actions artifact that holds the read map
// recorded at a commit: selection-maps-<full commit hash>.
const ArtifactPrefix = "selection-maps-"

// BaselinePrefix names the artifact that holds the coverage baseline
// main published beside the maps of the same commit:
// coverage-baseline-<full commit hash>.
const BaselinePrefix = "coverage-baseline-"

// Window is how many first-parent ancestors of the merge-base Fetch
// tries after the merge-base itself.
const Window = 50

// GH runs the gh command with args and returns its standard output.
type GH func(ctx context.Context, args ...string) ([]byte, error)

// Fetch returns the maps of the first of commits, newest first, that has
// both a selection-maps and a coverage-baseline artifact: a run merges
// what it skipped from the one and gates on the other, so a commit with
// only one of them counts as having neither. A failing gh call, such as
// one without a login, stops the search: the maps then count as missing,
// with gh's reason.
func Fetch(ctx context.Context, gh GH, commits []string) (*Maps, error) {
	for _, c := range commits {
		maps, err := Artifact(ctx, gh, ArtifactPrefix+c)
		if err != nil {
			return nil, err
		}
		if maps == 0 {
			continue
		}
		if baseline, err := Artifact(ctx, gh, BaselinePrefix+c); err != nil || baseline == 0 {
			if err != nil {
				return nil, err
			}
			continue
		}
		archive, err := gh(ctx, "api", fmt.Sprintf("repos/{owner}/{repo}/actions/artifacts/%d/zip", maps))
		if err != nil {
			return nil, fmt.Errorf("%w: download %s%s: %w", ErrMaps, ArtifactPrefix, c, err)
		}
		m, err := unpack(archive)
		if err != nil {
			return nil, fmt.Errorf("%s%s: %w", ArtifactPrefix, c, err)
		}
		if m.Commit != c {
			return nil, fmt.Errorf("%w: %s%s records commit %s", ErrMaps, ArtifactPrefix, c, m.Commit)
		}
		return m, nil
	}
	return nil, fmt.Errorf("%w: no %s and %s artifacts for the merge-base or its %d first-parent ancestors",
		ErrMaps, ArtifactPrefix, BaselinePrefix, Window)
}

// Artifact returns the ID of the newest unexpired artifact called name, or
// 0 when there is none.
func Artifact(ctx context.Context, gh GH, name string) (int64, error) {
	out, err := gh(ctx, "api", "--method", "GET", "repos/{owner}/{repo}/actions/artifacts",
		"-f", "name="+name, "-f", "per_page=10")
	if err != nil {
		return 0, fmt.Errorf("%w: list the artifacts: %w", ErrMaps, err)
	}
	var listing struct {
		Artifacts []struct {
			ID      int64 `json:"id"`
			Expired bool  `json:"expired"`
		} `json:"artifacts"`
	}
	if err := json.Unmarshal(out, &listing); err != nil {
		return 0, fmt.Errorf("%w: the artifact listing: %w", ErrMaps, err)
	}
	for _, a := range listing.Artifacts {
		if !a.Expired {
			return a.ID, nil
		}
	}
	return 0, nil
}

// unpack parses the read map at the root of a zip archive. An archive with
// any other file is refused: the artifact is reads.json alone, so another
// file means a writer this reader does not know.
func unpack(archive []byte) (*Maps, error) {
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrMaps, err)
	}
	var reads []byte
	for _, f := range zr.File {
		if f.Name != ReadsFile {
			return nil, fmt.Errorf("%w: the artifact holds %s beside %s", ErrMaps, f.Name, ReadsFile)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrMaps, f.Name, err)
		}
		raw, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrMaps, f.Name, err)
		}
		reads = raw
	}
	if reads == nil {
		return nil, fmt.Errorf("%w: the artifact has no %s", ErrMaps, ReadsFile)
	}
	return Parse(reads)
}

// Command returns a GH that runs gh on PATH in dir, so {owner}/{repo}
// resolve to the repository dir checks out.
func Command(dir string) GH {
	return func(ctx context.Context, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, "gh", args...)
		cmd.Dir = dir
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("gh %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
		}
		return out, nil
	}
}
