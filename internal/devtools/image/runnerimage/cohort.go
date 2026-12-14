package runnerimage

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// CohortContext is the build context of kind at version when that is one
// of in's approved other versions: a copy of the kind's directory in a
// temporary directory, its Dockerfile rendered with the version's pins
// and, for ansible, the version's dependency lock as requirements.lock.
// cleanup removes it. The kind's own directory builds an empty version or
// the default one, and then dir is empty and cleanup does nothing. A
// version that is neither is refused, since it has no reviewed pins.
func CohortContext(root, kind, version string, in Inputs) (dir string, cleanup func(), err error) {
	noop := func() {}
	var selected *Tool
	for _, entry := range in.Cohorts[kind] {
		if entry.Version == version {
			selected = &entry
			break
		}
	}
	if selected == nil {
		if version == "" || version == in.Tools[kind].Version {
			return "", noop, nil
		}
		return "", noop, fmt.Errorf("%w: %s %s: version is not an approved build input", ErrRunnerImage, kind, version)
	}
	temp, err := os.MkdirTemp("", "infraweave-image-context-")
	if err != nil {
		return "", noop, fmt.Errorf("%w: %w", ErrRunnerImage, err)
	}
	cleanup = func() { _ = os.RemoveAll(temp) }
	context := filepath.Join(temp, "context")
	source := filepath.Join(root, filepath.FromSlash(Directory), "runner-"+kind)
	if err := copyTree(source, context); err != nil {
		cleanup()
		return "", noop, err
	}
	dockerfile := filepath.Join(context, "Dockerfile")
	before, err := os.ReadFile(dockerfile) //nolint:gosec // the copy just made
	if err == nil {
		var after string
		if after, err = Render(kind, string(before), in, selected); err == nil {
			err = os.WriteFile(dockerfile, []byte(after), 0o644) //nolint:gosec // a build context's Dockerfile
		}
	}
	if err == nil && kind == "ansible" {
		err = copyFile(filepath.Join(context, "cohorts", version+".lock"), filepath.Join(context, "requirements.lock"), 0o644)
	}
	if err != nil {
		cleanup()
		return "", noop, fmt.Errorf("%w: %s %s build context: %w", ErrRunnerImage, kind, version, err)
	}
	return context, cleanup, nil
}

// copyTree copies the regular files and directories below source to
// target, keeping their modes, without Python's __pycache__ directories
// and .pyc files, which no image installs.
func copyTree(source, target string) error {
	err := filepath.WalkDir(source, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == "__pycache__" && d.IsDir() {
			return filepath.SkipDir
		}
		if strings.HasSuffix(d.Name(), ".pyc") || d.Name() == "__pycache__" {
			return nil
		}
		rel, err := filepath.Rel(source, p)
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		info, err := d.Info()
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		dest := filepath.Join(target, rel)
		if d.IsDir() {
			return os.MkdirAll(dest, info.Mode().Perm()|0o700)
		}
		return copyFile(p, dest, info.Mode().Perm())
	})
	if err != nil {
		return fmt.Errorf("%w: copy %s: %w", ErrRunnerImage, source, err)
	}
	return nil
}

// copyFile copies source to target, created with mode.
func copyFile(source, target string, mode fs.FileMode) error {
	content, err := os.ReadFile(source) //nolint:gosec // a file of the build context
	if err == nil {
		err = os.WriteFile(target, content, mode) //nolint:gosec // a file of the temporary build context
	}
	if err != nil {
		return fmt.Errorf("copy %s: %w", source, err)
	}
	return nil
}
