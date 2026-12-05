package coverage

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/test/lab/suite"
)

// Collect prepares the profiles for a PR gate. Each selected feature and
// suite replaces its old profile. Cached unit and native package profiles
// arrive with the current run.
func Collect(ctx context.Context, artifacts, previous, out, base, module string) error {
	oldFiles, err := changedSources(ctx, base, module)
	if err != nil {
		return err
	}
	if previous != "" {
		if err := inherit(previous, out, oldFiles); err != nil {
			return err
		}
	}
	dirs, err := os.ReadDir(artifacts)
	if err != nil {
		return fmt.Errorf("read coverage artifacts: %w", err)
	}
	for _, d := range dirs {
		if !d.IsDir() || !strings.HasPrefix(d.Name(), "cover-") {
			continue
		}
		if err := collectWorkload(ctx, filepath.Join(artifacts, d.Name()), out, d.Name()); err != nil {
			return err
		}
	}
	return nil
}

// OverlayVCS replaces the VCS suite's baseline with the latest passing
// nightly profile, retaining blocks only for unchanged Go source files.
func OverlayVCS(ctx context.Context, file, out, revision, module string) error {
	changed, err := changedSources(ctx, revision, module)
	if err != nil {
		return err
	}
	p := profile{}
	if err := p.readFile(file, changed); err != nil {
		return fmt.Errorf("read nightly VCS coverage: %w", err)
	}
	return p.writeFile(filepath.Join(out, "suite", "vcs.out"))
}

func changedSources(ctx context.Context, base, module string) (map[string]bool, error) {
	files := map[string]bool{}
	if base == "" {
		return files, nil
	}
	raw, err := exec.CommandContext(ctx, "git", "diff", "--no-renames", "--name-only", "-z", base, "HEAD", "--").Output()
	if err != nil {
		return nil, fmt.Errorf("diff coverage baseline: %w", err)
	}
	for _, name := range strings.Split(string(raw), "\x00") {
		if strings.HasSuffix(name, ".go") {
			files[module+"/"+name] = true
		}
	}
	return files, nil
}

func inherit(previous, out string, changed map[string]bool) error {
	catalog, err := suite.Load()
	if err != nil {
		return fmt.Errorf("read suite catalogue: %w", err)
	}
	err = filepath.WalkDir(previous, func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(name, ".out") {
			return err
		}
		key, err := filepath.Rel(previous, name)
		if err != nil {
			return fmt.Errorf("resolve baseline profile path: %w", err)
		}
		keep, err := retained(filepath.ToSlash(key), catalog)
		if !keep || err != nil {
			return err
		}
		p := profile{}
		if err := p.readFile(name, changed); err != nil {
			return err
		}
		return p.writeFile(filepath.Join(out, key))
	})
	if err != nil {
		return fmt.Errorf("inherit coverage baseline: %w", err)
	}
	return nil
}

func retained(key string, catalog *suite.Catalog) (bool, error) {
	kind, name, _ := strings.Cut(key, "/")
	switch kind {
	case "feature":
		_, file, _ := strings.Cut(name, "/")
		_, err := os.Stat(filepath.Join("test", "acceptance", filepath.FromSlash(strings.TrimSuffix(file, ".out"))))
		if os.IsNotExist(err) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("inspect feature %s: %w", file, err)
		}
		return true, nil
	case "suite":
		_, err := catalog.Suite(strings.TrimSuffix(name, ".out"))
		return err == nil, nil
	case "cloud":
		suiteName, file, _ := strings.Cut(name, "/")
		selected, err := catalog.Suite(suiteName)
		_, ok := selected.Checks[strings.TrimSuffix(file, ".out")]
		return err == nil && (ok || selected.Partition == "managed-cloud-workers" && file == "runtime.out"), nil
	default:
		return true, nil
	}
}

func collectWorkload(ctx context.Context, dir, out, artifact string) error {
	if name, ok := strings.CutPrefix(artifact, "cover-accept-"); ok {
		return collectFeatures(ctx, dir, out, name)
	}
	if name, ok := strings.CutPrefix(artifact, "cover-lab-"); ok {
		return Merge(ctx, dir, filepath.Join(out, "suite", name+".out"))
	}
	if name, ok := strings.CutPrefix(artifact, "cover-unit-"); ok {
		return collectProfile(ctx, dir, filepath.Join(out, "unit", name+".out"), true)
	}
	if artifact == "cover-native" {
		if err := collectProfile(ctx, dir, filepath.Join(out, "native", "packages.out"), true); err != nil {
			return err
		}
		// On a cache hit the subprocess data remains in the baseline.
		return writeCounters(ctx, dir, filepath.Join(out, "native", "subprocesses.out"), false)
	}
	return fmt.Errorf("%w: unknown coverage artifact %s", errProfile, artifact)
}

func collectFeatures(ctx context.Context, artifact, out, partition string) error {
	for name, dir := range map[string]string{"test-binary": artifact, "shared": filepath.Join(artifact, "by-feature-shared")} {
		if err := writeCounters(ctx, dir, filepath.Join(out, "partition", partition+"-"+name+".out"), false); err != nil {
			return err
		}
	}
	root := filepath.Join(artifact, "by-feature")
	err := filepath.WalkDir(root, func(name string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() || !strings.HasSuffix(name, ".feature") {
			return err
		}
		feature, err := filepath.Rel(root, name)
		if err != nil {
			return fmt.Errorf("resolve feature profile path: %w", err)
		}
		return writeCounters(ctx, name, filepath.Join(out, "feature", partition, feature+".out"), false)
	})
	if err != nil {
		return fmt.Errorf("collect %s feature coverage: %w", partition, err)
	}
	return nil
}

func collectProfile(ctx context.Context, dir, out string, required bool) error {
	p := profile{}
	file := filepath.Join(dir, "coverage.out")
	if _, err := os.Stat(file); os.IsNotExist(err) {
		return writeCounters(ctx, dir, out, required)
	}
	if err := p.readFile(file, nil); err != nil {
		return err
	}
	return p.writeFile(out)
}

func runtimeProfile(ctx context.Context, dir string) (profile, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return profile{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list coverage counters: %w", err)
	}
	if !slices.ContainsFunc(entries, func(e os.DirEntry) bool { return !e.IsDir() && strings.HasPrefix(e.Name(), "covmeta.") }) {
		return profile{}, nil
	}
	output, err := os.CreateTemp("", "infraweave-coverage-*.out")
	if err != nil {
		return nil, fmt.Errorf("prepare runtime coverage conversion: %w", err)
	}
	defer os.Remove(output.Name())
	if err := output.Close(); err != nil {
		return nil, fmt.Errorf("close runtime coverage output: %w", err)
	}
	//nolint:gosec // Run Go's converter with path arguments from the coverage run.
	cmd := exec.CommandContext(ctx, "go", "tool", "covdata", "textfmt", "-i="+dir, "-o="+output.Name())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("read counters in %s: %w: %s", dir, err, strings.TrimSpace(stderr.String()))
	}
	p := profile{}
	if err := p.readFile(output.Name(), nil); err != nil {
		return nil, fmt.Errorf("read counters in %s: %w", dir, err)
	}
	return p, nil
}

func writeCounters(ctx context.Context, dir, out string, required bool) error {
	p, err := runtimeProfile(ctx, dir)
	if err != nil {
		return err
	}
	if len(p) == 0 {
		if required {
			return fmt.Errorf("%w: no coverage for %s", errProfile, dir)
		}
		return nil
	}
	return p.writeFile(out)
}

// Merge writes one profile for the coverage gate from every text profile
// and raw counter directory under root.
func Merge(ctx context.Context, root, out string) error {
	p, err := mergedProfile(ctx, root, out)
	if err != nil {
		return err
	}
	return p.writeFile(out)
}

func mergedProfile(ctx context.Context, root, out string) (profile, error) {
	p := profile{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == out || strings.HasPrefix(d.Name(), ".") && path != root {
			if err == nil && d.IsDir() {
				return filepath.SkipDir
			}
			return err
		}
		if !d.IsDir() && strings.HasSuffix(path, ".out") {
			return p.readFile(path, nil)
		}
		if d.IsDir() {
			runtime, err := runtimeProfile(ctx, path)
			if err != nil {
				return err
			}
			for loc, block := range runtime {
				old, exists := p[loc]
				if exists && old.statements != block.statements {
					return fmt.Errorf("%w: conflicting blocks at %s", errProfile, loc)
				}
				block.hit = block.hit || old.hit
				p[loc] = block
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("merge coverage: %w", err)
	}
	if len(p) == 0 {
		return nil, fmt.Errorf("%w: no coverage data under %s", errProfile, root)
	}
	return p, nil
}
