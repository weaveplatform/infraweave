package readmap_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/plan/maps"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/readmap"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

const commit = "0123456789abcdef0123456789abcdef01234567"

func writeFile(t *testing.T, file, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func runMapsWith(t *testing.T, s readmap.Settings, args ...string) (string, error) {
	t.Helper()
	return runMapsIn(t, s, readmap.Repository{}, args...)
}

func runMapsTested(t *testing.T, s readmap.Settings, tested func(context.Context) ([]string, error), args ...string) (string, error) {
	t.Helper()
	return runMapsIn(t, s, readmap.Repository{Tested: tested}, args...)
}

func runMapsIn(t *testing.T, s readmap.Settings, repo readmap.Repository, args ...string) (string, error) {
	t.Helper()
	cmd := readmap.NewCommand(func(*cobra.Command) (readmap.Settings, error) {
		return s, nil
	}, repo)
	var out strings.Builder
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(t.Context())
	return out.String(), err
}

// maps alone prints its help, which names no feature map, and a failing
// settings load fails each subcommand.
func TestUnitMapsAloneHelpsAndFailsOnItsSettings(t *testing.T) {
	out, err := runMapsWith(t, readmap.Settings{})
	if err != nil || !strings.Contains(out, "reads") || strings.Contains(out, "features") {
		t.Errorf("maps alone = %q, %v; want its help without a features subcommand", out, err)
	}
	loadErr := errors.New("settings")
	for _, args := range [][]string{{"reads", "dir"}, {"fetch", commit}, {"landed"}, {"publish", "dir"}} {
		cmd := readmap.NewCommand(func(*cobra.Command) (readmap.Settings, error) { return readmap.Settings{}, loadErr }, readmap.Repository{})
		cmd.SetArgs(args)
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		if err := cmd.ExecuteContext(t.Context()); !errors.Is(err, loadErr) {
			t.Errorf("maps %s with failing settings = %v", args[0], err)
		}
	}
}

// maps reads merges every recording in the directory into one read map
// for the commit, and refuses a missing output, commit or recording.
func TestUnitMapsReadsMergesTheRecordings(t *testing.T) {
	dir := t.TempDir()
	recordings := filepath.Join(dir, "reads")
	writeFile(t, filepath.Join(recordings, "a-1.jsonl"), `{"package":"internal/a","path":"docs/x.md","kind":"file"}`+"\n")
	writeFile(t, filepath.Join(recordings, "b-2.jsonl"), `{"package":"internal/b","path":"docs","kind":"dir"}`+"\n")
	output := filepath.Join(dir, selection.ReadsFile)
	out, err := runMapsWith(t, readmap.Settings{Output: output, Commit: commit}, "reads", recordings)
	if err != nil || !strings.Contains(out, "merged the reads of 2 packages") {
		t.Fatalf("maps reads = %q, %v", out, err)
	}
	m, err := selection.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if a := m.Reads["internal/a"]; !slices.Equal(a.Files, []string{"docs/x.md"}) || !slices.Equal(m.Reads["internal/b"].Dirs, []string{"docs"}) {
		t.Errorf("reads = %+v", m.Reads)
	}
	tested := func(context.Context) ([]string, error) { return []string{"internal/a", "internal/quiet"}, nil }
	if _, err := runMapsTested(t, readmap.Settings{Output: output, Commit: commit}, tested, "reads", recordings); err != nil {
		t.Fatal(err)
	}
	// internal/b recorded reads but is no tested package, as a nested
	// fixture module's test is not, so it drops out.
	if m, err = selection.Load(dir); err != nil || len(m.Reads) != 2 || len(m.Reads["internal/quiet"].Files) != 0 ||
		!slices.Equal(m.Reads["internal/a"].Files, []string{"docs/x.md"}) {
		t.Errorf("reads with the tested packages = %+v, %v", m, err)
	}
	failing := func(context.Context) ([]string, error) { return nil, errors.New("go list failed") }
	if _, err := runMapsTested(t, readmap.Settings{Output: output, Commit: commit}, failing, "reads", recordings); !errors.Is(err, readmap.ErrRecord) {
		t.Errorf("a failing package list: %v", err)
	}
	for name, c := range map[string]struct {
		s    readmap.Settings
		arg  string
		want error
	}{
		"no output":       {readmap.Settings{Commit: commit}, recordings, readmap.ErrNoOutput},
		"no commit":       {readmap.Settings{Output: output}, recordings, readmap.ErrNoCommit},
		"short commit":    {readmap.Settings{Output: output, Commit: "abc"}, recordings, nil},
		"missing records": {readmap.Settings{Output: output, Commit: commit}, filepath.Join(dir, "none"), nil},
		"unwritable":      {readmap.Settings{Output: filepath.Join(dir, "none", "reads.json"), Commit: commit}, recordings, readmap.ErrRecord},
	} {
		_, err := runMapsWith(t, c.s, "reads", c.arg)
		if err == nil || c.want != nil && !errors.Is(err, c.want) {
			t.Errorf("%s: maps reads = %v, want %v", name, err, c.want)
		}
	}
}

// A pull request's run joins its recordings with main's read map: a
// package Go's cache replayed keeps main's reads, a recorded one takes the
// run's, and a nested fixture's recording or a deleted package drops out.
func TestUnitMapsJoinTheRunsRecordingsWithMainsMaps(t *testing.T) {
	dir := t.TempDir()
	main := strings.Repeat("a", 40)
	base := filepath.Join(dir, "main")
	writeFile(t, filepath.Join(base, selection.ReadsFile), `{"schema": 3, "commit": "`+main+`", "reads": {
		"internal/replayed": {"files": ["docs/old.md"], "dirs": []},
		"internal/recorded": {"files": ["docs/stale.md"], "dirs": []},
		"internal/deleted": {"files": ["docs/x.md"], "dirs": []}}}`)
	recordings := filepath.Join(dir, "reads")
	writeFile(t, filepath.Join(recordings, "a-1.jsonl"), `{"package":"internal/recorded","path":"docs/new.md","kind":"file"}`+"\n"+
		`{"package":"fixture","path":"go.mod","kind":"file"}`+"\n")
	repo := readmap.Repository{
		Tested: func(context.Context) ([]string, error) {
			return []string{"internal/replayed", "internal/recorded", "internal/new"}, nil
		},
	}
	reads := filepath.Join(dir, "out", selection.ReadsFile)
	if err := os.MkdirAll(filepath.Dir(reads), 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := runMapsIn(t, readmap.Settings{Output: reads, Commit: commit, Base: base}, repo, "reads", recordings); err != nil {
		t.Fatal(err)
	}
	m, err := selection.Load(filepath.Dir(reads))
	if err != nil {
		t.Fatal(err)
	}
	wantReads := map[string][]string{"internal/replayed": {"docs/old.md"}, "internal/recorded": {"docs/new.md"}, "internal/new": {}}
	if len(m.Reads) != len(wantReads) || m.Commit != commit {
		t.Errorf("reads = %+v at %s, want %v at %s", m.Reads, m.Commit, wantReads, commit)
	}
	for d, files := range wantReads {
		if got := m.Reads[d].Files; !slices.Equal(got, files) {
			t.Errorf("%s reads %v, want %v", d, got, files)
		}
	}
	for name, s := range map[string]readmap.Settings{
		"reads without main's map": {Output: reads, Commit: commit, Base: filepath.Join(dir, "none")},
		"reads with a broken map":  {Output: reads, Commit: commit, Base: dir},
	} {
		if name == "reads with a broken map" {
			writeFile(t, filepath.Join(dir, selection.ReadsFile), "{}")
		}
		if _, err := runMapsIn(t, s, repo, "reads", recordings); !errors.Is(err, readmap.ErrRecord) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Without a package list, main's entries fill in every package the
	// run did not record.
	if _, err := runMapsWith(t, readmap.Settings{Output: reads, Commit: commit, Base: base}, "reads", recordings); err != nil {
		t.Fatal(err)
	}
	if m, err = selection.Load(filepath.Dir(reads)); err != nil || len(m.Reads["internal/deleted"].Files) != 1 {
		t.Errorf("reads without a package list = %+v, %v", m, err)
	}
}

// maps fetch writes a commit's read map into a directory, and maps publish
// rekeys a landed run's read map to main's commit; neither writes a file
// beside reads.json.
func TestUnitMapsFetchAndPublish(t *testing.T) {
	dir := t.TempDir()
	run := filepath.Join(dir, "run")
	main := strings.Repeat("c", 40)
	older := strings.Repeat("b", 40)
	fetched := &selection.Maps{Commit: commit, Reads: map[string]selection.Read{"internal/a": {Files: []string{}, Dirs: []string{}}}}
	repo := readmap.Repository{Fetch: func(_ context.Context, c string) (*selection.Maps, error) {
		if c != commit {
			return nil, errors.New("no artifact")
		}
		return fetched, nil
	}}
	if out, err := runMapsIn(t, readmap.Settings{Output: run}, repo, "fetch", commit); err != nil || !strings.Contains(out, "fetched the read map of "+commit) {
		t.Fatalf("maps fetch = %q, %v", out, err)
	}
	for name, c := range map[string]struct {
		s    readmap.Settings
		repo readmap.Repository
		arg  string
		want error
	}{
		"no output":       {readmap.Settings{}, repo, commit, readmap.ErrNoOutput},
		"no GitHub":       {readmap.Settings{Output: run}, readmap.Repository{}, commit, readmap.ErrRecord},
		"no artifact":     {readmap.Settings{Output: run}, repo, older, readmap.ErrRecord},
		"unwritable":      {readmap.Settings{Output: filepath.Join(dir, "file", "x")}, repo, commit, readmap.ErrRecord},
		"unwritable maps": {readmap.Settings{Output: filepath.Join(dir, "x")}, readmap.Repository{Fetch: func(context.Context, string) (*selection.Maps, error) { return &selection.Maps{Commit: "bad"}, nil }}, commit, readmap.ErrRecord},
	} {
		if name == "unwritable" {
			writeFile(t, filepath.Join(dir, "file"), "")
		}
		if _, err := runMapsIn(t, c.s, c.repo, "fetch", c.arg); !errors.Is(err, c.want) {
			t.Errorf("fetch with %s: %v, want %v", name, err, c.want)
		}
	}
	published := filepath.Join(dir, "published")
	out, err := runMapsWith(t, readmap.Settings{Output: published, Commit: main}, "publish", run)
	if err != nil || !strings.Contains(out, "published the read map of "+main) {
		t.Fatalf("maps publish = %q, %v", out, err)
	}
	m, err := selection.Load(published)
	if err != nil {
		t.Fatal(err)
	}
	if m.Commit != main || len(m.Reads) != 1 {
		t.Errorf("published = %+v", m)
	}
	for _, d := range []string{run, published} {
		entries, err := os.ReadDir(d)
		if err != nil || len(entries) != 1 || entries[0].Name() != selection.ReadsFile {
			t.Errorf("%s holds %v, %v; want reads.json alone", d, entries, err)
		}
	}
	for name, c := range map[string]struct {
		s    readmap.Settings
		arg  string
		want error
	}{
		"no output":  {readmap.Settings{Commit: main}, run, readmap.ErrNoOutput},
		"no commit":  {readmap.Settings{Output: published}, run, readmap.ErrNoCommit},
		"no maps":    {readmap.Settings{Output: published, Commit: main}, filepath.Join(dir, "none"), readmap.ErrRecord},
		"bad commit": {readmap.Settings{Output: published, Commit: "main"}, run, readmap.ErrRecord},
		"unwritable": {readmap.Settings{Output: filepath.Join(dir, "file", "x"), Commit: main}, run, readmap.ErrRecord},
	} {
		if _, err := runMapsWith(t, c.s, "publish", c.arg); !errors.Is(err, c.want) {
			t.Errorf("publish with %s: %v, want %v", name, err, c.want)
		}
	}
}

// landedRepository finds the landed record of commit alone: run 42 of
// merge commit merge.
func landedRepository(merge string) readmap.Repository {
	return readmap.Repository{Landed: func(_ context.Context, c string) (*selection.Record, error) {
		switch c {
		case commit:
			return &selection.Record{Commit: c, Name: merge, Run: 42, Maps: 1, Baseline: 2, Landed: true}, nil
		case "broken":
			return nil, errors.New("HTTP 502")
		}
		return nil, nil
	}}
}

// maps landed appends the run and its merge commit to the output, keeping
// what the file held, as GitHub Actions reads its step outputs.
func TestUnitMapsLandedWritesTheRunAndItsMergeCommit(t *testing.T) {
	merge := strings.Repeat("d", 40)
	output := filepath.Join(t.TempDir(), "github-output")
	writeFile(t, output, "earlier=1\n")
	out, err := runMapsIn(t, readmap.Settings{Output: output, Commit: commit}, landedRepository(merge), "landed")
	if err != nil || out != "Publishing for "+commit+" what run 42 recorded at "+merge+", of the same tree.\n" {
		t.Fatalf("maps landed = %q, %v", out, err)
	}
	if raw, err := repofiles.Read(t, output); err != nil || string(raw) != "earlier=1\nrun=42\nmerge="+merge+"\n" {
		t.Errorf("output = %q, %v", raw, err)
	}
	for name, c := range map[string]struct {
		s    readmap.Settings
		repo readmap.Repository
		want error
	}{
		"no output":            {readmap.Settings{Commit: commit}, landedRepository(merge), readmap.ErrNoOutput},
		"no commit":            {readmap.Settings{Output: output}, landedRepository(merge), readmap.ErrNoCommit},
		"no GitHub":            {readmap.Settings{Output: output, Commit: commit}, readmap.Repository{}, readmap.ErrRecord},
		"a failed lookup":      {readmap.Settings{Output: output, Commit: "broken"}, landedRepository(merge), readmap.ErrRecord},
		"an unwritable output": {readmap.Settings{Output: filepath.Join(output, "x"), Commit: commit}, landedRepository(merge), readmap.ErrRecord},
	} {
		if _, err := runMapsIn(t, c.s, c.repo, "landed"); !errors.Is(err, c.want) {
			t.Errorf("landed with %s: %v, want %v", name, err, c.want)
		}
	}
}

// A commit no successful pull-request run tested leaves the output as it
// was, says so and passes: the publish workflow then publishes nothing.
func TestUnitMapsLandedWithoutARunPublishesNothing(t *testing.T) {
	other := strings.Repeat("e", 40)
	output := filepath.Join(t.TempDir(), "github-output")
	out, err := runMapsIn(t, readmap.Settings{Output: output, Commit: other}, landedRepository(other), "landed")
	if err != nil || out != "No successful pull-request run tested the tree of "+other+". Nothing is published.\n" {
		t.Errorf("maps landed = %q, %v", out, err)
	}
	if _, err := os.Stat(output); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the output was written: %v", err)
	}
}
