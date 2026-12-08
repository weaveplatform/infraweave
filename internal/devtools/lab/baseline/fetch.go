package baseline

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/plan/maps"
)

// maxArchive bounds the baseline archive Fetch holds in memory.
const maxArchive = 2 << 30

// Fetch downloads the coverage-baseline-<commit> artifact through gh into
// out, which must not exist or be empty, and checks that it is commit's. It returns
// ErrNoBaseline when no unexpired artifact exists for commit.
func Fetch(ctx context.Context, gh selection.GH, commit, out string) error {
	name := selection.BaselinePrefix + commit
	id, err := selection.Artifact(ctx, gh, name)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	if id == 0 {
		return fmt.Errorf("%w for commit %s: no unexpired %s artifact", ErrNoBaseline, commit, name)
	}
	archive, err := gh(ctx, "api", fmt.Sprintf("repos/{owner}/{repo}/actions/artifacts/%d/zip", id))
	if err != nil {
		return fmt.Errorf("%w: download %s: %w", ErrBaseline, name, err)
	}
	if err := emptyDir(out); err != nil {
		return err
	}
	if err := unzip(archive, out); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	b, err := Load(out)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if b.Commit != commit {
		return fmt.Errorf("%w: %s is the baseline of commit %s", ErrBaseline, name, b.Commit)
	}
	return nil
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
