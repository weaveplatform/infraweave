package image

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// The images' recipes, relative to the repository root: a target whose
// name starts with server is built from ServerDockerfile, one that starts
// with worker from WorkerDockerfile.
const (
	ServerDockerfile = "deploy/infraweave-image/server.Dockerfile"
	WorkerDockerfile = "deploy/infraweave-image/Dockerfile"
)

// Sums is the file in a binaries directory that lists the binaries'
// SHA-256.
const Sums = "SHA256SUMS"

// Recipe is an image's recipe: sha256: and the hex SHA-256 of its
// Dockerfile followed by its binaries' SHA256SUMS. The io.infraweave.recipe
// label carries it, and build.py verify computes the same digest to check
// the label a pushed image's provenance records.
func Recipe(dockerfile, sums []byte) string {
	h := sha256.New()
	h.Write(dockerfile)
	h.Write(sums)
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// TargetRecipe is the recipe of target built from binaries, a directory
// relative to root or absolute.
func TargetRecipe(root, target, binaries string) (string, error) {
	var dockerfile string
	switch {
	case strings.HasPrefix(target, TargetServer):
		dockerfile = ServerDockerfile
	case strings.HasPrefix(target, TargetWorker):
		dockerfile = WorkerDockerfile
	default:
		return "", fmt.Errorf("%w: %s is neither a server nor a worker target", ErrImage, target)
	}
	d, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(dockerfile))) //nolint:gosec // the repository's own Dockerfile
	if err != nil {
		return "", fmt.Errorf("%w: %s's recipe: %w", ErrImage, target, err)
	}
	dir := within(root, binaries)
	s, err := os.ReadFile(filepath.Join(dir, Sums)) //nolint:gosec // the binaries directory the caller names
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("%w: %s has no %s: run infraweave-image binaries first", ErrImage, dir, Sums)
	}
	if err != nil {
		return "", fmt.Errorf("%w: %s's recipe: %w", ErrImage, target, err)
	}
	return Recipe(d, s), nil
}

// within is dir, or dir below root when it is relative.
func within(root, dir string) string {
	if filepath.IsAbs(dir) {
		return dir
	}
	return filepath.Join(root, dir)
}
