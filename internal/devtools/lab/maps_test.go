package lab

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/drift"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/plan/maps"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// The maps commands read the repository that holds the checker's
// directory: its tested packages, its feature files, and main's maps at a
// commit or the newest of its first parents, as plan looks them up.
func TestUnitMapsReadTheRepositoryOfTheirDirectory(t *testing.T) {
	root := t.TempDir()
	feature := filepath.Join(root, "test", "acceptance", "features", "stacks", "create.feature")
	if err := os.MkdirAll(filepath.Dir(feature), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(feature, []byte("Feature: create\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	head, parent := strings.Repeat("a", 40), strings.Repeat("b", 40)
	var listed []string
	checker := drift.Checker{
		Git: func(_ context.Context, dir string, args ...string) ([]byte, error) {
			switch {
			case dir == "sub" && slices.Equal(args, []string{"rev-parse", "--show-toplevel"}):
				return []byte(root + "\n"), nil
			case dir == root && slices.Equal(args, []string{"rev-list", "--first-parent", "--max-count=51", head, "--"}):
				return []byte(head + "\n" + parent + "\n"), nil
			case dir == root:
				return nil, errors.New("unknown revision")
			}
			return nil, errors.New("not a git repository: " + dir)
		},
		GH: func(dir string) selection.GH {
			return func(_ context.Context, args ...string) ([]byte, error) {
				if dir != root {
					return nil, errors.New("gh ran in " + dir)
				}
				for _, a := range args {
					if name, ok := strings.CutPrefix(a, "name="+selection.ArtifactPrefix); ok {
						listed = append(listed, name)
					}
				}
				return []byte(`{"artifacts":[]}`), nil
			}
		},
		Tested: func(_ context.Context, dir string) ([]string, error) {
			if dir != root {
				return nil, errors.New("go list ran in " + dir)
			}
			return []string{"internal/a"}, nil
		},
		Dir: "sub",
	}
	r := mapsRepository(checker)
	if tested, err := r.Tested(t.Context()); err != nil || !slices.Equal(tested, []string{"internal/a"}) {
		t.Errorf("Tested = %v, %v", tested, err)
	}
	if features, err := r.Features(t.Context()); err != nil || !slices.Equal(features, []string{"features/stacks/create.feature"}) {
		t.Errorf("Features = %v, %v", features, err)
	}
	checker.Catalog = capabilityprofile.Load
	if suites, err := mapsRepository(checker).Suites(t.Context()); err != nil || !slices.Contains(suites, "local-machine/kubernetes-worker-execution") ||
		!slices.Contains(suites, "local-machine/product-feature-acceptance") {
		t.Errorf("Suites = %v, %v", suites, err)
	}
	checker.Catalog = func() (*capabilityprofile.Catalog, error) { return nil, errors.New("no suites") }
	if _, err := mapsRepository(checker).Suites(t.Context()); err == nil || !strings.Contains(err.Error(), "the suites") {
		t.Errorf("Suites without a catalog = %v", err)
	}
	if _, err := r.Fetch(t.Context(), head); !errors.Is(err, selection.ErrMaps) || !slices.Equal(listed, []string{head, parent}) {
		t.Errorf("Fetch without maps = %v, listing %v", err, listed)
	}
	if _, err := r.Fetch(t.Context(), parent); err == nil || !strings.Contains(err.Error(), "unknown revision") {
		t.Errorf("Fetch of a commit git does not know = %v", err)
	}
	checker.Dir = "elsewhere"
	outside := mapsRepository(checker)
	for name, call := range map[string]func() error{
		"Tested":   func() error { _, err := outside.Tested(t.Context()); return err },
		"Features": func() error { _, err := outside.Features(t.Context()); return err },
		"Fetch":    func() error { _, err := outside.Fetch(t.Context(), head); return err },
	} {
		if err := call(); err == nil || !strings.Contains(err.Error(), "find the repository") {
			t.Errorf("%s outside a repository = %v", name, err)
		}
	}
}
