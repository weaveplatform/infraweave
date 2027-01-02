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

	"github.com/weaveplatform/infraweave/internal/devtools/lab/readmap"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/maps"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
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

// catalogue names the recording jobs of the features' test binary in
// these tests.
func catalogue(context.Context) ([]string, error) {
	return []string{
		"local-machine/go-acceptance-packages", "local-machine/policy-workflows", "local-machine/product-feature-acceptance",
		"local-machine/product-feature-acceptance/core", "local-machine/product-feature-acceptance/terraform",
	}, nil
}

// record writes one recording line per path of pkg into the recording
// job's directory under recordings; a path ending in / is a walked
// directory.
func record(t *testing.T, recordings, job, pkg string, paths ...string) {
	t.Helper()
	var b strings.Builder
	for _, p := range paths {
		kind := "file"
		if d, ok := strings.CutSuffix(p, "/"); ok {
			p, kind = d, "dir"
		}
		b.WriteString(`{"package":"` + pkg + `","path":"` + p + `","kind":"` + kind + `"}` + "\n")
	}
	writeFile(t, filepath.Join(recordings, job, strings.ReplaceAll(pkg, "/", "-")+"-1.jsonl"), b.String())
}

// mergeWith runs maps reads over recordings with base as main's read map
// and returns the merged map.
func mergeWith(t *testing.T, repo readmap.Repository, base, recordings string) *selection.Maps {
	t.Helper()
	dir := t.TempDir()
	baseDir := ""
	if base != "" {
		baseDir = filepath.Join(dir, "main")
		writeFile(t, filepath.Join(baseDir, selection.ReadsFile), base)
	}
	output := filepath.Join(dir, selection.ReadsFile)
	if _, err := runMapsIn(t, readmap.Settings{Output: output, Commit: commit, Base: baseDir}, repo, "reads", recordings); err != nil {
		t.Fatal(err)
	}
	m, err := selection.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// maps reads merges each recording job's directory into one read map for
// the commit, by source, and refuses a missing output, commit or
// recording.
func TestUnitMapsReadsMergesTheRecordings(t *testing.T) {
	dir := t.TempDir()
	recordings := filepath.Join(dir, "reads")
	record(t, recordings, "reads-unit-ubuntu-latest", "internal/a", "docs/x.md")
	record(t, recordings, "reads-unit-windows-latest", "internal/a", "docs/w.md")
	record(t, recordings, "reads-local-machine-go-acceptance-packages", "internal/b", "docs/")
	output := filepath.Join(dir, selection.ReadsFile)
	out, err := runMapsWith(t, readmap.Settings{Output: output, Commit: commit}, "reads", recordings)
	if err != nil || !strings.Contains(out, "merged the reads of 2 packages") {
		t.Fatalf("maps reads = %q, %v", out, err)
	}
	m, err := selection.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	a := m.Reads["internal/a"]
	if !slices.Equal(a.Files, []string{"docs/w.md", "docs/x.md"}) || !slices.Equal(a.Sources["unit-linux"].Files, []string{"docs/x.md"}) ||
		!slices.Equal(a.Sources["unit-windows"].Files, []string{"docs/w.md"}) || len(a.Sources) != 2 ||
		!slices.Equal(m.Reads["internal/b"].Sources["go-acceptance-packages"].Dirs, []string{"docs"}) {
		t.Errorf("reads = %+v", m.Reads)
	}
	tested := func(context.Context) ([]string, error) { return []string{"internal/a", "internal/quiet"}, nil }
	if _, err := runMapsTested(t, readmap.Settings{Output: output, Commit: commit}, tested, "reads", recordings); err != nil {
		t.Fatal(err)
	}
	// internal/b recorded reads but is no tested package, as a nested
	// fixture module's test is not, so it drops out.
	if m, err = selection.Load(dir); err != nil || len(m.Reads) != 2 || len(m.Reads["internal/quiet"].Files) != 0 ||
		len(m.Reads["internal/quiet"].Sources) != 0 || !slices.Equal(m.Reads["internal/a"].Files, []string{"docs/w.md", "docs/x.md"}) {
		t.Errorf("reads with the tested packages = %+v, %v", m, err)
	}
	failing := func(context.Context) ([]string, error) { return nil, errors.New("go list failed") }
	if _, err := runMapsTested(t, readmap.Settings{Output: output, Commit: commit}, failing, "reads", recordings); !errors.Is(err, readmap.ErrRecord) {
		t.Errorf("a failing package list: %v", err)
	}
	broken := filepath.Join(dir, "broken")
	writeFile(t, filepath.Join(broken, "reads-unit-ubuntu-latest", "a-1.jsonl"), `{"package":`)
	for name, c := range map[string]struct {
		s    readmap.Settings
		arg  string
		want error
	}{
		"no output":          {readmap.Settings{Commit: commit}, recordings, readmap.ErrNoOutput},
		"no commit":          {readmap.Settings{Output: output}, recordings, readmap.ErrNoCommit},
		"short commit":       {readmap.Settings{Output: output, Commit: "abc"}, recordings, repofiles.ErrRecording},
		"missing records":    {readmap.Settings{Output: output, Commit: commit}, filepath.Join(dir, "none"), readmap.ErrRecord},
		"a broken recording": {readmap.Settings{Output: output, Commit: commit}, broken, repofiles.ErrRecording},
		"unwritable":         {readmap.Settings{Output: filepath.Join(dir, "none", "reads.json"), Commit: commit}, recordings, readmap.ErrRecord},
	} {
		_, err := runMapsWith(t, c.s, "reads", c.arg)
		if err == nil || c.want != nil && !errors.Is(err, c.want) {
			t.Errorf("%s: maps reads = %v, want %v", name, err, c.want)
		}
	}
	if _, err := runMapsIn(t, readmap.Settings{Output: output, Commit: commit},
		readmap.Repository{Catalogue: func(context.Context) ([]string, error) { return nil, errors.New("catalogue") }},
		"reads", recordings); !errors.Is(err, readmap.ErrRecord) {
		t.Errorf("a failing catalogue: %v", err)
	}
}

// Each directory of the recording directory is one recording job's
// artifact; a name no job records as, a recording file merged into the
// directory itself, and two IDs of one artifact name are refused, so
// recordings of different jobs are never merged unseen.
func TestUnitMapsReadsRejectsAnUnknownRecordingDirectory(t *testing.T) {
	for name, c := range map[string]struct {
		entry string
		ids   []string
	}{
		"an unknown job":            {"reads-unit-plan9-latest/a-1.jsonl", nil},
		"a catalogue job not known": {"reads-local-machine-policy-workflows/a-1.jsonl", nil},
		"merged recordings":         {"a-1.jsonl", nil},
		"an ambiguous name":         {"reads-unit-ubuntu-latest/a-1.jsonl", []string{"local-machine/a-b", "local-machine/a/b"}},
	} {
		t.Run(name, func(t *testing.T) {
			recordings := t.TempDir()
			writeFile(t, filepath.Join(recordings, filepath.FromSlash(c.entry)), `{"package":"internal/a","path":"docs/x.md","kind":"file"}`+"\n")
			repo := readmap.Repository{Catalogue: func(context.Context) ([]string, error) { return c.ids, nil }}
			_, err := runMapsIn(t, readmap.Settings{Output: filepath.Join(t.TempDir(), selection.ReadsFile), Commit: commit}, repo, "reads", recordings)
			want, namesTop := readmap.ErrUnknownRecording, true
			if name == "an ambiguous name" {
				want, namesTop = readmap.ErrRecord, false
			}
			top, _, _ := strings.Cut(c.entry, "/")
			if !errors.Is(err, want) || namesTop && !strings.Contains(err.Error(), top) {
				t.Errorf("maps reads = %v, want %v naming %s", err, want, c.entry)
			}
		})
	}
}

// A pull request's run joins its recordings with main's read map: a
// package Go's cache replayed keeps main's reads, a recorded one takes the
// run's, and a nested fixture's recording or a deleted package drops out.
func TestUnitMapsJoinTheRunsRecordingsWithMainsMaps(t *testing.T) {
	dir := t.TempDir()
	main := strings.Repeat("a", 40)
	base := `{"schema": 4, "commit": "` + main + `", "reads": {
		"internal/replayed": {"files": ["docs/old.md"], "dirs": [], "sources": {"unit-linux": {"files": ["docs/old.md"], "dirs": []}}},
		"internal/recorded": {"files": ["docs/stale.md"], "dirs": [], "sources": {"unit-linux": {"files": ["docs/stale.md"], "dirs": []}}},
		"internal/deleted": {"files": ["docs/x.md"], "dirs": [], "sources": {"unit-linux": {"files": ["docs/x.md"], "dirs": []}}}}}`
	recordings := filepath.Join(dir, "reads")
	record(t, recordings, "reads-unit-ubuntu-latest", "internal/recorded", "docs/new.md")
	record(t, recordings, "reads-unit-ubuntu-latest", "fixture", "go.mod")
	repo := readmap.Repository{
		Tested: func(context.Context) ([]string, error) {
			return []string{"internal/replayed", "internal/recorded", "internal/new"}, nil
		},
	}
	m := mergeWith(t, repo, base, recordings)
	wantReads := map[string][]string{"internal/replayed": {"docs/old.md"}, "internal/recorded": {"docs/new.md"}, "internal/new": {}}
	if len(m.Reads) != len(wantReads) || m.Commit != commit {
		t.Errorf("reads = %+v at %s, want %v at %s", m.Reads, m.Commit, wantReads, commit)
	}
	for d, files := range wantReads {
		if got := m.Reads[d].Files; !slices.Equal(got, files) {
			t.Errorf("%s reads %v, want %v", d, got, files)
		}
	}
	reads := filepath.Join(dir, "out", selection.ReadsFile)
	if err := os.MkdirAll(filepath.Dir(reads), 0o750); err != nil {
		t.Fatal(err)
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
	if m := mergeWith(t, readmap.Repository{}, base, recordings); len(m.Reads["internal/deleted"].Files) != 1 {
		t.Errorf("reads without a package list = %+v", m)
	}
}

// A source that recorded nothing for a package, because Go's test cache
// replayed its tests, keeps main's entry for that source; one that
// recorded replaces its own entry alone.
func TestUnitMergeReadsKeepsASourceThatDidNotRecord(t *testing.T) {
	base := `{"schema": 4, "commit": "` + strings.Repeat("a", 40) + `", "reads": {"test/acceptance": {
		"files": [".github/workflows/a.yml", "docs/data/x.json"], "dirs": [], "sources": {
			"unit-linux": {"files": [".github/workflows/a.yml"], "dirs": []},
			"go-acceptance-packages": {"files": ["docs/data/x.json"], "dirs": []}}}}}`
	recordings := t.TempDir()
	record(t, recordings, "reads-local-machine-go-acceptance-packages", "test/acceptance", "docs/data/y.json")
	repo := readmap.Repository{
		Tested:    func(context.Context) ([]string, error) { return []string{"test/acceptance"}, nil },
		Catalogue: catalogue,
	}
	got := mergeWith(t, repo, base, recordings).Reads["test/acceptance"]
	if !slices.Equal(got.Files, []string{".github/workflows/a.yml", "docs/data/y.json"}) {
		t.Errorf("test/acceptance reads %v, want a.yml from unit-linux and y.json from go-acceptance-packages, not x.json", got.Files)
	}
	if !slices.Equal(got.Sources["unit-linux"].Files, []string{".github/workflows/a.yml"}) ||
		!slices.Equal(got.Sources["go-acceptance-packages"].Files, []string{"docs/data/y.json"}) {
		t.Errorf("test/acceptance's sources = %+v", got.Sources)
	}
}

// A parallel job partition the test selection did not select keeps main's entry,
// and one that ran, ran whole, so its recording replaces its own.
func TestUnitMergeReadsKeepsAParallelJobPartitionThatDidNotRun(t *testing.T) {
	const core, terraform = "local-machine/product-feature-acceptance/core", "local-machine/product-feature-acceptance/terraform"
	base := `{"schema": 4, "commit": "` + strings.Repeat("a", 40) + `", "reads": {"test/acceptance": {
		"files": ["docs/core-old.md", "docs/terraform.md"], "dirs": ["test/lab"], "sources": {
			"` + core + `": {"files": ["docs/core-old.md"], "dirs": []},
			"` + terraform + `": {"files": ["docs/terraform.md"], "dirs": ["test/lab"]}}}}}`
	recordings := t.TempDir()
	record(t, recordings, "reads-local-machine-product-feature-acceptance-core", "test/acceptance", "docs/core-new.md", "test/lab/hosting-environments/")
	repo := readmap.Repository{
		Tested:    func(context.Context) ([]string, error) { return []string{"test/acceptance"}, nil },
		Catalogue: catalogue,
	}
	got := mergeWith(t, repo, base, recordings).Reads["test/acceptance"]
	if !slices.Equal(got.Files, []string{"docs/core-new.md", "docs/terraform.md"}) {
		t.Errorf("test/acceptance reads %v, want terraform's base files and core's recorded ones, not core's base ones", got.Files)
	}
	// core's walk of a directory under terraform's is covered by it.
	if !slices.Equal(got.Dirs, []string{"test/lab"}) || !slices.Equal(got.Sources[core].Dirs, []string{"test/lab/hosting-environments"}) {
		t.Errorf("test/acceptance walks %v, sources %+v", got.Dirs, got.Sources)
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
			return &selection.Record{
				Commit: c, Merge: merge, Run: 42, Landed: true, Packs: true,
				Maps: selection.Artifact{ID: 1, Name: merge}, Baseline: selection.Artifact{ID: 2, Name: merge},
			}, nil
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
	if raw, err := repofiles.Read(t, output); err != nil || string(raw) != "earlier=1\nrun=42\nmerge="+merge+"\npacks=true\n" {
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
	if err != nil || out != "No successful pull-request run tested the tree of "+other+". Nothing of a pull request's run is published: the gate runs on it.\n" {
		t.Errorf("maps landed = %q, %v", out, err)
	}
	if _, err := os.Stat(output); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the output was written: %v", err)
	}
}

// A landed run whose test selection recorded nothing takes its first parent's
// artifacts: maps landed names that parent for each, for the publish
// workflow to fetch and republish under the pushed commit, and says the
// run packed no cache.
func TestUnitMapsLandedNamesTheAncestorToRepublish(t *testing.T) {
	merge, parent := strings.Repeat("d", 40), strings.Repeat("f", 40)
	repo := readmap.Repository{Landed: func(_ context.Context, c string) (*selection.Record, error) {
		return &selection.Record{
			Commit: c, Merge: merge, Run: 42, Landed: true,
			Maps:     selection.Artifact{ID: 7, Name: parent, From: parent},
			Baseline: selection.Artifact{ID: 8, Name: parent, From: parent},
		}, nil
	}}
	output := filepath.Join(t.TempDir(), "github-output")
	out, err := runMapsIn(t, readmap.Settings{Output: output, Commit: commit}, repo, "landed")
	want := "Publishing for " + commit + " what run 42 recorded at " + merge + ", of the same tree.\n" +
		"The run recorded no read map: republishing " + parent + "'s, the record of its first parent.\n" +
		"The run recorded no coverage baseline: republishing " + parent + "'s, the record of its first parent.\n" +
		"The run packed no Go cache: main's caches stay as they are.\n"
	if err != nil || out != want {
		t.Fatalf("maps landed = %q, %v; want %q", out, err, want)
	}
	if raw, err := repofiles.Read(t, output); err != nil ||
		string(raw) != "run=42\nmerge="+merge+"\npacks=false\nmaps-from="+parent+"\nbaseline-from="+parent+"\n" {
		t.Errorf("output = %q, %v", raw, err)
	}
}
