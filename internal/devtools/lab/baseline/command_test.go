package baseline_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/baseline"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/maps"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

// repository is a Repository whose root is root and whose tree keeps every
// capability profile and parallel job partition firstRun writes.
func repository(root string, gh selection.GH) baseline.Repository {
	return baseline.Repository{
		Root: func(context.Context) (string, error) { return root, nil },
		Tree: func(string) (baseline.Tree, error) {
			return baseline.Tree{
				CapabilityProfiles:    []string{"local-machine/policy-workflows", "local-machine/retired-profile"},
				ParallelJobPartitions: corePartition,
			}, nil
		},
		Changed:  func(context.Context, string, string) ([]string, error) { return nil, nil },
		Module:   "example.com/cov",
		GH:       func(string) selection.GH { return gh },
		Go:       "go",
		Commands: command.Exec{},
	}
}

func runBaseline(t *testing.T, s baseline.Settings, repo baseline.Repository, args ...string) (string, error) {
	t.Helper()
	cmd := baseline.NewCommand(func(*cobra.Command) (baseline.Settings, error) { return s, nil }, repo)
	var out strings.Builder
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(t.Context())
	return out.String(), err
}

func TestUnitTheBaselineCommandsMergeCheckFetchAndPublish(t *testing.T) {
	bin := coverBinary(t)
	root := t.TempDir()
	repo := repository(root, nil)
	base := filepath.Join(t.TempDir(), "base")
	out, err := runBaseline(t, baseline.Settings{Output: base, Commit: first}, repo, "merge", firstRun(t, bin))
	if err != nil || out != "### Coverage baseline\n\n6 entries from this run.\n" {
		t.Fatalf("merge without a base = %q, %v", out, err)
	}

	// The second run ran the native packages alone, and the tree no longer
	// has local-machine/retired-profile.
	repo.Tree = func(string) (baseline.Tree, error) {
		return baseline.Tree{CapabilityProfiles: []string{"local-machine/policy-workflows"}, ParallelJobPartitions: corePartition}, nil
	}
	merged, cover := filepath.Join(t.TempDir(), "merged"), filepath.Join(t.TempDir(), "cover")
	run := t.TempDir()
	writeFile(t, filepath.Join(run, "cover-local-machine-go-acceptance-packages", baseline.ProfileFile), profile)
	out, err = runBaseline(t, baseline.Settings{Output: merged, Commit: second, Base: base, Cover: cover}, repo, "merge", run)
	if err != nil ||
		out != "### Coverage baseline\n\n1 entries from this run, 4 kept from main's baseline, 1 dropped with their capability profile or parallel job partition, 0 parts superseded.\n\n"+
			"- dropped `capability-profile/local-machine/retired-profile`\n" {
		t.Fatalf("merge with a base = %q, %v", out, err)
	}
	if got := profiled(t, filepath.Join(cover, filepath.FromSlash(baseline.ExpandedProfile))); len(got) != 4 {
		t.Errorf("merge --cover wrote the coverage of %v; want main's kept entries, which cover every package", got)
	}

	published := filepath.Join(t.TempDir(), "published")
	if _, err := runBaseline(t, baseline.Settings{Output: published, Commit: landed}, repo, "publish", merged); err != nil {
		t.Fatal(err)
	}
	if b, err := baseline.Load(published); err != nil || b.Commit != landed {
		t.Errorf("published = %+v, %v", b, err)
	}
	if _, err := runBaseline(t, baseline.Settings{Commit: landed}, repo, "check", published); err != nil {
		t.Errorf("check of the published baseline: %v", err)
	}
	if _, err := runBaseline(t, baseline.Settings{Commit: landed}, repo, "check", t.TempDir()); !errors.Is(err, baseline.ErrBaseline) {
		t.Errorf("check of a directory without %s: %v", baseline.File, err)
	}

	zipped := archive(t, map[string]string{baseline.File: `{"schema": 3, "commit": "` + landed + `", "entries": {}}`})
	fetched := filepath.Join(t.TempDir(), "fetched")
	if _, err := runBaseline(t, baseline.Settings{Output: fetched}, repository(root, artifactGH(landed, zipped)), "fetch", landed); err != nil {
		t.Fatal(err)
	}

	if out, err := runBaseline(t, baseline.Settings{}, repo); err != nil || !strings.Contains(out, "merge") {
		t.Errorf("baseline alone = %q, %v; want its help", out, err)
	}
}

func TestUnitTheBaselineCommandsRefuseMissingSettingsAndRepositories(t *testing.T) {
	repo := repository(t.TempDir(), nil)
	for _, args := range [][]string{{"merge", "run"}, {"fetch", first}, {"publish", "dir"}} {
		if _, err := runBaseline(t, baseline.Settings{Commit: first}, repo, args...); !errors.Is(err, baseline.ErrSettings) {
			t.Errorf("%v without --output: %v", args, err)
		}
	}
	if _, err := runBaseline(t, baseline.Settings{}, repo, "check", "dir"); !errors.Is(err, baseline.ErrSettings) {
		t.Errorf("check without --commit: %v", err)
	}
	failing := errors.New("no settings")
	cmd := func(args ...string) error {
		c := baseline.NewCommand(func(*cobra.Command) (baseline.Settings, error) { return baseline.Settings{}, failing }, repo)
		c.SetOut(io.Discard)
		c.SetErr(io.Discard)
		c.SetArgs(args)
		return c.ExecuteContext(t.Context())
	}
	for _, args := range [][]string{{"merge", "run"}, {"check", "dir"}, {"fetch", first}, {"publish", "dir"}} {
		if err := cmd(args...); !errors.Is(err, failing) {
			t.Errorf("%v with settings that fail to load: %v", args, err)
		}
	}
	lost := errors.New("not a repository")
	noRoot := repo
	noRoot.Root = func(context.Context) (string, error) { return "", lost }
	noTree := repo
	noTree.Tree = func(string) (baseline.Tree, error) { return baseline.Tree{}, lost }
	s := baseline.Settings{Output: t.TempDir(), Commit: first}
	for name, r := range map[string]baseline.Repository{"no root": noRoot, "no tree": noTree} {
		if _, err := runBaseline(t, s, r, "merge", t.TempDir()); !errors.Is(err, lost) {
			t.Errorf("merge with %s: %v", name, err)
		}
	}
	if _, err := runBaseline(t, s, noRoot, "fetch", first); !errors.Is(err, lost) {
		t.Errorf("fetch with no root: %v", err)
	}
	if _, err := runBaseline(
		t,
		baseline.Settings{Output: t.TempDir(), Commit: first},
		repo,
		"merge",
		filepath.Join(t.TempDir(), "missing"),
	); !errors.Is(
		err,
		baseline.ErrBaseline,
	) {
		t.Errorf("merge of a missing run: %v", err)
	}
	run := t.TempDir()
	writeFile(t, filepath.Join(run, "cover-local-machine-go-acceptance-packages", baseline.ProfileFile), profile)
	full := t.TempDir()
	writeFile(t, filepath.Join(full, "x"), "")
	if _, err := runBaseline(t, baseline.Settings{Output: t.TempDir(), Commit: first, Cover: full}, repo, "merge", run); !errors.Is(err, baseline.ErrBaseline) {
		t.Errorf("merge --cover into a full directory: %v", err)
	}
}

// With --if-recorded, a commit without a record is a notice, not a
// failure: nothing is written to --output and the --github-output file
// records recorded=false. A found baseline records recorded=true, and any
// other failure still fails.
func TestUnitFetchReportsACommitWithoutABaselineAndWritesNothing(t *testing.T) {
	root := t.TempDir()
	githubOutput := filepath.Join(t.TempDir(), "github-output")
	out := filepath.Join(t.TempDir(), "base")
	s := baseline.Settings{Output: out, IfRecorded: true, GitHubOutput: githubOutput}
	printed, err := runBaseline(t, s, repository(root, artifactGH(first, nil)), "fetch", landed)
	if err != nil || printed != "::notice::no coverage baseline is recorded for "+landed+"; the cloud coverage is not merged\n" {
		t.Fatalf("fetch --if-recorded of a commit without a record = %q, %v", printed, err)
	}
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("fetch wrote %s: %v", out, err)
	}
	if raw, err := repofiles.Read(t, githubOutput); err != nil || string(raw) != "recorded=false\n" {
		t.Errorf("the GitHub output = %q, %v", raw, err)
	}

	zipped := archive(t, map[string]string{baseline.File: `{"schema": 3, "commit": "` + landed + `", "entries": {}}`})
	found := filepath.Join(t.TempDir(), "found")
	s.Output = found
	if _, err := runBaseline(t, s, repository(root, artifactGH(landed, zipped)), "fetch", landed); err != nil {
		t.Fatal(err)
	}
	if raw, err := repofiles.Read(t, githubOutput); err != nil || string(raw) != "recorded=false\nrecorded=true\n" {
		t.Errorf("the GitHub output after a found baseline = %q, %v", raw, err)
	}
	if b, err := baseline.Load(found); err != nil || b.Commit != landed {
		t.Errorf("the found baseline = %+v, %v", b, err)
	}

	failing := func(context.Context, ...string) ([]byte, error) { return nil, errors.New("HTTP 502") }
	s.Output = filepath.Join(t.TempDir(), "failed")
	if _, err := runBaseline(t, s, repository(root, failing), "fetch", landed); !errors.Is(err, baseline.ErrBaseline) {
		t.Errorf("fetch --if-recorded with an API error = %v; want it to fail", err)
	}
	s.IfRecorded = false
	if _, err := runBaseline(t, s, repository(root, artifactGH(first, nil)), "fetch", landed); !errors.Is(err, baseline.ErrNoBaseline) {
		t.Errorf("fetch without --if-recorded of a commit without a record = %v; want ErrNoBaseline", err)
	}
}
