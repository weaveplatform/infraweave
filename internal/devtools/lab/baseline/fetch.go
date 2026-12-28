package baseline

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/maps"
)

// maxArchive bounds the baseline archive Fetch holds in memory.
const maxArchive = 2 << 30

// Fetch downloads the coverage baseline of the record of commit through gh
// into out, which must not exist or be empty, and checks that it is the
// artifact's. The record is the coverage-baseline-<commit> artifact main
// published, or, before the publish workflow finishes, the
// coverage-baseline-<merge commit> artifact of the landed pull request's
// run that tested commit's tree, which Fetch rekeys to commit as baseline
// publish does. It takes an ancestor's only where the landed record does,
// when that run recorded no coverage, so commit's tree has its first
// parent's: baseline merge --commit publishes what it merged as the
// run's own, so another tree's coverage would otherwise pass for
// commit's. It returns ErrNoBaseline when commit has no record.
func Fetch(ctx context.Context, gh selection.GH, tree Tree, commit, out string) error {
	rec, err := selection.Require(ctx, gh, commit)
	if errors.Is(err, selection.ErrNoRecord) {
		return fmt.Errorf("%w: %w", ErrNoBaseline, err)
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	name := selection.BaselinePrefix + rec.Baseline.Name
	dir := out
	rekey := rec.Baseline.Name != commit
	if rekey {
		if dir, err = os.MkdirTemp("", "landed-baseline-"); err != nil {
			return fmt.Errorf("%w: %w", ErrBaseline, err)
		}
		defer func() { _ = os.RemoveAll(dir) }()
	}
	b, err := download(ctx, gh, rec.Baseline.ID, dir)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if b.Commit != rec.Baseline.Name {
		return fmt.Errorf("%w: %s is the baseline of commit %s", ErrBaseline, name, b.Commit)
	}
	if rekey {
		return Publish(dir, out, commit, tree)
	}
	return nil
}

// download writes the baseline of artifact id to dir, which must not exist or
// be empty, and loads it.
func download(ctx context.Context, gh selection.GH, id int64, dir string) (*Baseline, error) {
	if err := emptyDir(dir); err != nil {
		return nil, err
	}
	archive, err := gh(ctx, "api", fmt.Sprintf("repos/{owner}/{repo}/actions/artifacts/%d/zip", id))
	if err != nil {
		return nil, fmt.Errorf("%w: download artifact %d: %w", ErrBaseline, id, err)
	}
	if err := unzip(archive, dir); err != nil {
		return nil, err
	}
	return Load(dir)
}

// unzip writes the archive's files below out, refusing a name that would
// land outside it.
func unzip(archive []byte, out string) error {
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, "/") {
			continue
		}
		if !filepath.IsLocal(f.Name) {
			return fmt.Errorf("%w: the archive names %q", ErrBaseline, f.Name)
		}
		to := filepath.Join(out, filepath.FromSlash(f.Name))
		if err := os.MkdirAll(filepath.Dir(to), 0o750); err != nil {
			return fmt.Errorf("%w: %w", ErrBaseline, err)
		}
		if err := extract(f, to); err != nil {
			return err
		}
	}
	return nil
}

// extract writes one archived file, refusing a name the archive already
// wrote.
func extract(f *zip.File, to string) error {
	if _, err := os.Lstat(to); err == nil {
		return fmt.Errorf("%w: the archive names %s twice", ErrBaseline, f.Name)
	}
	rc, err := f.Open()
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrBaseline, f.Name, err)
	}
	raw, err := io.ReadAll(io.LimitReader(rc, maxArchive))
	_ = rc.Close()
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrBaseline, f.Name, err)
	}
	if err := os.WriteFile(to, raw, 0o600); err != nil {
		return fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	return nil
}
