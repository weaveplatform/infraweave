package drift_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/drift"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/plan/maps"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

const (
	head = "1111111111111111111111111111111111111111"
	old  = "2222222222222222222222222222222222222222"
)

func write(t *testing.T, file, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// fixture is a repository root with two feature files and a maps
// directory recorded at old, which covers internal/a and one feature.
func fixture(t *testing.T) (root, maps string) {
	t.Helper()
	root = t.TempDir()
	write(t, filepath.Join(root, "test/acceptance/features/a/x.feature"), "Feature: x\n Scenario: x\n  Given a step\n")
	write(t, filepath.Join(root, "test/acceptance/features/a/y.feature"), "Feature: y\n Scenario: y\n  Given a step\n")
	write(t, filepath.Join(root, "test/acceptance/features/a/notes.md"), "not a feature\n")
	maps = filepath.Join(root, "maps")
	write(t, filepath.Join(maps, selection.ReadsFile), `{"schema":1,"commit":"`+old+`","reads":{"internal/a":{"files":[],"dirs":[]}}}`)
	write(t, filepath.Join(maps, selection.FeaturesFile), `{"schema":1,"commit":"`+old+`","features":{"features/a/x.feature":{"packages":["p"],"steps":[]}}}`)
	return root, maps
}

// fakeGit answers the git commands a check runs; times are the commit
// times in seconds.
func fakeGit(root string, times map[string]int64) func(context.Context, string, ...string) ([]byte, error) {
	return func(_ context.Context, _ string, args ...string) ([]byte, error) {
		switch {
		case args[0] == "rev-parse" && args[1] == "--show-toplevel":
			return []byte(root + "\n"), nil
		case args[0] == "rev-parse":
			return []byte(head + "\n"), nil
		case args[0] == "rev-list":
			return []byte(head + "\n" + old + "\n"), nil
		case args[0] == "show":
			s, ok := times[args[3]]
			if !ok {
				return nil, errors.New("unknown commit")
			}
			return fmt.Appendf(nil, "%d\n", s), nil
		}
		return nil, fmt.Errorf("unexpected git %v", args)
	}
}

func failingTested(root string, times map[string]int64) drift.Checker {
	return drift.Checker{
		Git:    fakeGit(root, times),
		Tested: func(context.Context, string) ([]string, error) { return nil, errors.New("go list") },
		Dir:    root,
	}
}

func checker(root string, times map[string]int64, tested []string) drift.Checker {
	return drift.Checker{
		Git:    fakeGit(root, times),
		Tested: func(context.Context, string) ([]string, error) { return tested, nil },
		Dir:    root,
	}
}

// Current maps that cover every tested package and feature pass; stale
// maps, a package without an entry and a feature without one fail.
func TestUnitCheckFindsStaleOrIncompleteMaps(t *testing.T) {
	root, maps := fixture(t)
	c := checker(root, map[string]int64{head: 100000, old: 100000 - 3600}, []string{"internal/a"})
	res, err := c.Check(t.Context(), drift.Settings{Directory: maps})
	if err != nil {
		t.Fatal(err)
	}
	if res.Age != time.Hour || !slices.Equal(res.Features, []string{"features/a/y.feature"}) || len(res.Packages) != 0 {
		t.Errorf("result = %+v", res)
	}
	c = checker(root, map[string]int64{head: 200000, old: 100000}, []string{"internal/a", "internal/b"})
	res, err = c.Check(t.Context(), drift.Settings{Directory: maps})
	if err != nil {
		t.Fatal(err)
	}
	problems := strings.Join(res.Problems(drift.DefaultMaxAge), "\n")
	for _, want := range []string{"older than the head", "no entry for the tested package internal/b", "no entry for features/a/y.feature"} {
		if !strings.Contains(problems, want) {
			t.Errorf("problems lack %q:\n%s", want, problems)
		}
	}
}

// Without --directory the check fetches the newest maps of HEAD's first
// parents.
func TestUnitCheckFetchesTheNewestMaps(t *testing.T) {
	root, _ := fixture(t)
	c := checker(root, map[string]int64{head: 1, old: 1}, nil)
	var asked []string
	c.GH = func(string) selection.GH {
		return func(_ context.Context, args ...string) ([]byte, error) {
			asked = append(asked, strings.Join(args, " "))
			return []byte(`{"artifacts":[]}`), nil
		}
	}
	if _, err := c.Check(t.Context(), drift.Settings{}); !errors.Is(err, drift.ErrDrift) || len(asked) != 2 {
		t.Errorf("Check without maps = %v after %v", err, asked)
	}
}

func TestUnitCheckRefusesWhatItCannotRead(t *testing.T) {
	root, maps := fixture(t)
	times := map[string]int64{head: 1, old: 1}
	for name, c := range map[string]struct {
		c   drift.Checker
		dir string
	}{
		"no repository": {drift.Checker{Git: func(context.Context, string, ...string) ([]byte, error) { return nil, errors.New("no") }, Dir: root}, maps},
		"no maps":       {checker(root, times, nil), filepath.Join(root, "none")},
		"no head time":  {checker(root, map[string]int64{old: 1}, nil), maps},
		"no maps time":  {checker(root, map[string]int64{head: 1}, nil), maps},
		"no packages":   {failingTested(root, times), maps},
	} {
		if _, err := c.c.Check(t.Context(), drift.Settings{Directory: c.dir}); !errors.Is(err, drift.ErrDrift) {
			t.Errorf("%s: Check = %v", name, err)
		}
	}
	bad := checker(root, times, nil)
	bad.Git = func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		if args[0] == "show" {
			return []byte("soon\n"), nil
		}
		return fakeGit(root, times)(ctx, dir, args...)
	}
	if _, err := bad.Check(t.Context(), drift.Settings{Directory: maps}); !errors.Is(err, drift.ErrDrift) {
		t.Errorf("an unreadable commit time: %v", err)
	}
	if err := os.RemoveAll(filepath.Join(root, "test")); err != nil {
		t.Fatal(err)
	}
	if _, err := checker(root, times, nil).Check(t.Context(), drift.Settings{Directory: maps}); !errors.Is(err, drift.ErrDrift) {
		t.Errorf("no feature files: %v", err)
	}
}

func run(t *testing.T, s drift.Settings, c drift.Checker) (string, error) {
	t.Helper()
	cmd := drift.NewCommand(func(*cobra.Command) (drift.Settings, error) { return s, nil }, c)
	var out strings.Builder
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs(nil)
	err := cmd.ExecuteContext(t.Context())
	return out.String(), err
}

func TestUnitCommandFailsOnDrift(t *testing.T) {
	root, maps := fixture(t)
	write(t, filepath.Join(maps, selection.FeaturesFile), `{"schema":1,"commit":"`+old+`","features":{
		"features/a/x.feature":{"packages":["p"],"steps":[]},"features/a/y.feature":{"packages":["p"],"steps":[]}}}`)
	current := checker(root, map[string]int64{head: 100, old: 50}, []string{"internal/a"})
	out, err := run(t, drift.Settings{Directory: maps}, current)
	if err != nil || !strings.Contains(out, "The maps are current") {
		t.Errorf("current maps = %q, %v", out, err)
	}
	stale := checker(root, map[string]int64{head: 100000, old: 50}, []string{"internal/a"})
	out, err = run(t, drift.Settings{Directory: maps, MaxAge: time.Minute}, stale)
	if !errors.Is(err, drift.ErrDrift) || !strings.Contains(out, "beyond 1m0s") {
		t.Errorf("stale maps = %q, %v", out, err)
	}
	if _, err := run(t, drift.Settings{Directory: filepath.Join(root, "none")}, current); !errors.Is(err, drift.ErrDrift) {
		t.Errorf("missing maps: %v", err)
	}
	loadErr := errors.New("settings")
	cmd := drift.NewCommand(func(*cobra.Command) (drift.Settings, error) { return drift.Settings{}, loadErr }, current)
	cmd.SetArgs(nil)
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	if err := cmd.ExecuteContext(t.Context()); !errors.Is(err, loadErr) {
		t.Errorf("a settings error: %v", err)
	}
	if d := drift.Default(); d.Tested == nil || d.Git == nil || d.GH == nil {
		t.Error("Default lacks a command")
	}
}

// TestedDirs lists the fixture module, whose tree the walk records as
// this test's read, and keeps the packages with tests.
func TestUnitTestedDirsListsThePackagesWithTests(t *testing.T) {
	const fixture = "internal/devtools/lab/plan/testdata/module"
	if err := repofiles.Walk(t, fixture, func(string, fs.DirEntry, error) error { return nil }); err != nil {
		t.Fatal(err)
	}
	dirs, err := drift.TestedDirs(t.Context(), filepath.Join(repofiles.Root(t), filepath.FromSlash(fixture)))
	if err != nil || len(dirs) == 0 {
		t.Fatalf("TestedDirs = %v, %v", dirs, err)
	}
	if _, err := drift.TestedDirs(t.Context(), t.TempDir()); err == nil {
		t.Error("TestedDirs outside a module succeeded")
	}
}
