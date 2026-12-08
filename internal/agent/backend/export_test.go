package backend

import (
	"path/filepath"
	"testing"
)

// SetWorkingDirectory makes the relative paths Configure resolves, and
// the project root it walks, start from dir for the rest of the test.
// It replaces package state, so a test that calls it never runs in
// parallel.
func SetWorkingDirectory(t *testing.T, dir string) {
	t.Helper()
	previous := abs
	abs = func(p string) (string, error) {
		if filepath.IsAbs(p) {
			return filepath.Clean(p), nil
		}
		return filepath.Join(dir, p), nil
	}
	t.Cleanup(func() { abs = previous })
}
