//go:build labcoverage

package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func TestUnitControllerCoverageSocketIsPrivate(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("/tmp", "iwcov-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	closeCoverage, err := startCoverageSocket(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer closeCoverage()
	if info, err := os.Stat(filepath.Join(dir, coverageSocket)); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("coverage socket was not private: %v", err)
	}
}
