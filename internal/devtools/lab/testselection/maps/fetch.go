package maps

import (
	"archive/zip"
	"bytes"
	"context"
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

// Fetch returns the read map of the record of the first of commits, a
// first-parent chain newest first, that has one, keyed by that commit.
// The first LandedDepth commits may have a landed record, the rest only a
// published one. A record holds both the maps and the coverage baseline:
// a run merges what it skipped from the one and gates on the other, so a
// commit with only one of them counts as having neither. A failing gh
// call, such as one without a login, stops the search: the maps then
// count as missing, with gh's reason.
func Fetch(ctx context.Context, gh GH, commits []string) (*Maps, error) {
	for i, c := range commits {
		rec, err := Recorded(ctx, gh, c, i < LandedDepth)
		if err != nil {
			return nil, err
		}
		if rec != nil {
			return Download(ctx, gh, rec)
		}
	}
	return nil, fmt.Errorf("%w: no record of the merge-base or its %d first-parent ancestors: no %s and %s artifacts",
		ErrMaps, Window, ArtifactPrefix, BaselinePrefix)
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
