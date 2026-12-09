package lab

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/baseline"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/plan/maps"
)

// commitAll commits everything in dir, a new repository, and returns the
// commit; git runs without the user's identity, hooks or signing.
func commitAll(t *testing.T, dir string) string {
	t.Helper()
	var out []byte
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"commit", "-q", "-m", "tree"}, {"rev-parse", "HEAD"}} {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{
			"-c", "user.name=lab", "-c", "user.email=lab@example.com", "-c", "commit.gpgsign=false",
			"-c", "core.hooksPath=" + os.DevNull, "-c", "init.defaultBranch=main",
		}, args...)...)
		cmd.Dir = dir
		var err error
		if out, err = cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return strings.TrimSpace(string(out))
}

func labFile(t *testing.T, file, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestUnitBaselineMergesInTheRepositoryAgainstItsHistory(t *testing.T) {
	repo := repository(t)
	labFile(t, filepath.Join(repo, "test", "acceptance", "features", "x.feature"), "Feature: x\n")
	head := commitAll(t, repo)
	tl := defaultTools()
	tl.dir = repo
	profile := "mode: atomic\n" + acceptancerun.Module + "/internal/x/x.go:3.20,5.2 1 1\n"

	unit := t.TempDir()
	labFile(t, filepath.Join(unit, "cover-unit-ubuntu-latest", baseline.ProfileFile), profile)
	base := filepath.Join(t.TempDir(), "base")
	if _, errOut, code := runWith(t, tl, "baseline", "merge", "-o", base, "--commit", head, unit); code != 0 {
		t.Fatalf("merge: %s", errOut)
	}
	run := t.TempDir()
	labFile(t, filepath.Join(run, "cover-local-machine-go-acceptance-packages", baseline.ProfileFile), profile)
	cover := filepath.Join(t.TempDir(), "cover")
	out, errOut, code := runWith(t, tl, "baseline", "merge", "-o", filepath.Join(t.TempDir(), "out"), "--commit", head, "--base", base, "--cover", cover, run)
	if code != 0 || !strings.Contains(out, "1 entries from this run, 1 kept from main's baseline") {
		t.Fatalf("merge with a base: %d %s %s", code, out, errOut)
	}
	if _, err := os.Stat(filepath.Join(cover, filepath.FromSlash(baseline.ExpandedProfile))); err != nil {
		t.Error(err)
	}

	// An entry of a commit the repository lacks cannot be checked against
	// the tree.
	orphan := filepath.Join(t.TempDir(), "orphan")
	if _, errOut, code := runWith(t, tl, "baseline", "merge", "-o", orphan, "--commit", strings.Repeat("1", 40), unit); code != 0 {
		t.Fatalf("merge: %s", errOut)
	}
	if _, errOut, code := runWith(t, tl, "baseline", "merge", "-o", filepath.Join(t.TempDir(), "out"), "--commit", head, "--base", orphan,
		"--cover", filepath.Join(t.TempDir(), "cover"), run); code != 1 || !strings.Contains(errOut, "the files changed since 1111") {
		t.Errorf("an entry of a missing commit: %d %s", code, errOut)
	}
	tl.dir = repository(t)
	labFile(t, filepath.Join(tl.dir, "test", "acceptance", "features", "x.feature"), "Feature: x\n")
	if _, errOut, code := runWith(t, tl, "baseline", "merge", "-o", filepath.Join(t.TempDir(), "out"), "--commit", head,
		"--cover", filepath.Join(t.TempDir(), "cover"), run); code != 1 || !strings.Contains(errOut, "the files changed since") {
		t.Errorf("outside a git repository: %d %s", code, errOut)
	}
	tl.dir = repository(t)
	if _, errOut, code := runWith(t, tl, "baseline", "merge", "-o", filepath.Join(t.TempDir(), "out"), "--commit", head, run); code != 1 ||
		!strings.Contains(errOut, "feature files") {
		t.Errorf("without feature files: %d %s", code, errOut)
	}
}

// A commit main published no baseline for exits 3, which a workflow tells
// from the 1 of every other failure.
func TestUnitBaselineFetchExitsApartForACommitWithNoBaselineAndOtherwiseFails(t *testing.T) {
	commit := strings.Repeat("a", 40)
	tl := defaultTools()
	tl.dir = repository(t)
	for name, want := range map[string]struct {
		gh   func(context.Context, ...string) ([]byte, error)
		code int
		msg  string
	}{
		"no artifact": {
			gh:   func(context.Context, ...string) ([]byte, error) { return []byte(`{"artifacts":[]}`), nil },
			code: baseline.ExitNoBaseline, msg: "no recorded baseline for commit " + commit,
		},
		"an API error": {
			gh:   func(context.Context, ...string) ([]byte, error) { return nil, errors.New("HTTP 502") },
			code: 1, msg: "HTTP 502",
		},
	} {
		tl.gh = func(string) selection.GH { return want.gh }
		_, errOut, code := runWith(t, tl, "baseline", "fetch", "-o", filepath.Join(t.TempDir(), "base"), commit)
		if code != want.code || !strings.Contains(errOut, want.msg) {
			t.Errorf("%s: exit %d, %q; want exit %d naming %q", name, code, errOut, want.code, want.msg)
		}
	}
}
