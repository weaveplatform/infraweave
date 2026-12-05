package labcoverage

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
)

// MaximumSnapshotBytes bounds the metadata and counters from one process.
const MaximumSnapshotBytes = 64 << 20

var (
	errArchive = errors.New("invalid Go coverage archive")
	metaName   = regexp.MustCompile(`^covmeta\.([a-f0-9]{32})$`)
	countName  = regexp.MustCompile(`^covcounters\.([a-f0-9]{32})\.[0-9]+\.[0-9]+$`)
)

// Present reports whether a previously validated snapshot is still available.
func Present(directory string) bool {
	files, err := os.ReadDir(directory)
	if err != nil || len(files) != 2 || files[0].Type() != 0 || files[1].Type() != 0 {
		return false
	}
	counters := countName.FindStringSubmatch(files[0].Name())
	meta := metaName.FindStringSubmatch(files[1].Name())
	return len(meta) == 2 && len(counters) == 2 && meta[1] == counters[1]
}

// Store retains a complete snapshot at destination. A truncated or invalid
// response leaves no directory for the coverage gate to consume.
func Store(r io.Reader, destination string) error {
	parent := filepath.Dir(destination)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return fmt.Errorf("prepare coverage archive destination: %w", err)
	}
	scratch, err := os.MkdirTemp(parent, ".snapshot-")
	if err != nil {
		return fmt.Errorf("prepare coverage archive scratch directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	if err := unpack(r, scratch); err != nil {
		return err
	}
	if err := os.Rename(scratch, destination); err != nil {
		return fmt.Errorf("retain coverage snapshot: %w", err)
	}
	return nil
}

func unpack(r io.Reader, dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("open coverage extraction directory: %w", err)
	}
	defer func() { _ = root.Close() }()
	input := &io.LimitedReader{R: r, N: MaximumSnapshotBytes + 1}
	archive := tar.NewReader(input)
	var meta, counters string
	for {
		h, err := archive.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read coverage archive: %w", err)
		}
		if h.Typeflag != tar.TypeReg || h.Size <= 0 || h.Size > input.N {
			return fmt.Errorf("%w: entry must be a regular, bounded coverage file", errArchive)
		}
		switch {
		case meta == "" && metaName.MatchString(h.Name):
			meta = metaName.FindStringSubmatch(h.Name)[1]
		case counters == "" && countName.MatchString(h.Name):
			counters = countName.FindStringSubmatch(h.Name)[1]
		default:
			return fmt.Errorf("%w: unexpected or repeated entry", errArchive)
		}
		if err := unpackFile(archive, root, h.Name); err != nil {
			return err
		}
	}
	if input.N == 0 || meta == "" || meta != counters {
		return fmt.Errorf("%w: expected one matching pair of metadata and counters", errArchive)
	}
	return nil
}

func unpackFile(r io.Reader, root *os.Root, name string) error {
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create a coverage file: %w", err)
	}
	_, copyErr := io.Copy(f, r)
	if err := errors.Join(copyErr, f.Close()); err != nil {
		return fmt.Errorf("write a coverage file: %w", err)
	}
	return nil
}
