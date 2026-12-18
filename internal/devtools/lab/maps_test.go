package lab

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/drift"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/maps"
)

// The maps commands read the repository that holds the checker's
// directory: its tested packages, and main's read map at a commit or the
// newest of its first parents, as test selection looks it up.
func TestUnitMapsReadTheRepositoryOfTheirDirectory(t *testing.T) {
	root := t.TempDir()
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
				path := strings.TrimPrefix(args[len(args)-1], "repos/{owner}/{repo}/")
				switch {
				case strings.HasPrefix(path, "git/commits/"):
					return []byte(`{"tree":{"sha":"t"}}`), nil
				case strings.HasPrefix(path, "commits/"):
					return []byte(`[]`), nil
				}
				if name, ok := strings.CutPrefix(path, "actions/artifacts?name="+selection.ArtifactPrefix); ok {
					listed = append(listed, strings.TrimSuffix(name, "&per_page=100"))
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
	// The recording jobs that run the features' test binary are named for
	// the tree's capability profiles and parallel job partitions.
	if ids, err := r.Catalogue(t.Context()); err != nil || !slices.Contains(ids, "local-machine/policy-workflows") ||
		!slices.Contains(ids, "local-machine/product-feature-acceptance/core") {
		t.Errorf("Catalogue = %v, %v", ids, err)
	}
	if _, err := r.Fetch(t.Context(), head); !errors.Is(err, selection.ErrMaps) || !slices.Equal(listed, []string{head, parent}) {
		t.Errorf("Fetch without maps = %v, listing %v", err, listed)
	}
	if _, err := r.Fetch(t.Context(), parent); err == nil || !strings.Contains(err.Error(), "unknown revision") {
		t.Errorf("Fetch of a commit git does not know = %v", err)
	}
	if rec, err := r.Landed(t.Context(), head); err != nil || rec != nil {
		t.Errorf("Landed of a commit no pull request landed = %+v, %v", rec, err)
	}
	checker.Dir = "elsewhere"
	outside := mapsRepository(checker)
	for name, call := range map[string]func() error{
		"Tested": func() error { _, err := outside.Tested(t.Context()); return err },
		"Fetch":  func() error { _, err := outside.Fetch(t.Context(), head); return err },
		"Landed": func() error { _, err := outside.Landed(t.Context(), head); return err },
	} {
		if err := call(); err == nil || !strings.Contains(err.Error(), "find the repository") {
			t.Errorf("%s outside a repository = %v", name, err)
		}
	}
}
