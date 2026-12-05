package labcoverage

import (
	"archive/tar"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/coverage"
)

// ServerPath is the coverage route on the lab server's operator listener.
const ServerPath = "/operator/v1/lab-coverage"

// ContentType distinguishes a runtime snapshot from an API error response.
const ContentType = "application/x-tar"

// Write sends the process's Go metadata and atomic counters as a tar archive.
// The runtime writes the canonical covdata filenames into a private directory.
func Write(w io.Writer, scratch string) error {
	dir, err := os.MkdirTemp(scratch, "coverage-")
	if err != nil {
		return fmt.Errorf("create coverage snapshot: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err := coverage.WriteMetaDir(dir); err != nil {
		return fmt.Errorf("write coverage metadata: %w", err)
	}
	if err := coverage.WriteCountersDir(dir); err != nil {
		return fmt.Errorf("write coverage counters: %w", err)
	}
	return archiveSnapshot(w, dir)
}

func archiveSnapshot(w io.Writer, dir string) error {
	files, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("list coverage snapshot: %w", err)
	}
	archive := tar.NewWriter(w)
	for _, entry := range files {
		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("read coverage file metadata: %w", err)
		}
		header, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return fmt.Errorf("encode coverage file metadata: %w", err)
		}
		if err := archive.WriteHeader(header); err != nil {
			return fmt.Errorf("write coverage archive header: %w", err)
		}
		if err := copyFile(archive, filepath.Join(dir, entry.Name())); err != nil {
			return err
		}
	}
	if err := archive.Close(); err != nil {
		return fmt.Errorf("finish coverage archive: %w", err)
	}
	return nil
}

func copyFile(w io.Writer, path string) error {
	f, err := os.Open(path) //nolint:gosec // only covers files within the private directory created above
	if err != nil {
		return fmt.Errorf("open coverage file: %w", err)
	}
	defer func() { _ = f.Close() }()
	if _, err := io.Copy(w, f); err != nil {
		return fmt.Errorf("write coverage archive data: %w", err)
	}
	return nil
}
