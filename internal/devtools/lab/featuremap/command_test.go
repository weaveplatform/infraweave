package featuremap_test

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

	"github.com/weaveplatform/infraweave/internal/devtools/lab/featuremap"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/misses"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/plan/maps"
)

func TestUnitJoinRefusesAFeatureThatCoversNoPackage(t *testing.T) {
	covered := &selection.Features{Schema: selection.Schema, Commit: commit, Features: map[string]selection.Feature{
		"features/a.feature": {Packages: []string{"p/a"}, Steps: []string{}},
	}}
	empty := &selection.Features{Schema: selection.Schema, Commit: commit, Features: map[string]selection.Feature{
		"features/a.feature": {Packages: []string{}, Steps: []string{}},
		"features/b.feature": {Packages: []string{}, Steps: []string{"s/b"}},
	}}
	if _, err := featuremap.Join(covered, empty); !errors.Is(err, featuremap.ErrRecord) ||
		!strings.Contains(err.Error(), "features/b.feature covers no package") {
		t.Errorf("Join = %v, want features/b.feature refused", err)
	}
}

func runMaps(t *testing.T, output string, args ...string) (string, error) {
	t.Helper()
	return runMapsWith(t, featuremap.Settings{Output: output}, args...)
}

func runMapsWith(t *testing.T, s featuremap.Settings, args ...string) (string, error) {
	t.Helper()
	return runMapsIn(t, s, featuremap.Repository{}, args...)
}

func runMapsTested(t *testing.T, s featuremap.Settings, tested func(context.Context) ([]string, error), args ...string) (string, error) {
	t.Helper()
	return runMapsIn(t, s, featuremap.Repository{Tested: tested}, args...)
}

func runMapsIn(t *testing.T, s featuremap.Settings, repo featuremap.Repository, args ...string) (string, error) {
	t.Helper()
	cmd := featuremap.NewCommand(func(*cobra.Command) (featuremap.Settings, error) {
		return s, nil
	}, repo)
	var out strings.Builder
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(t.Context())
	return out.String(), err
}

func TestUnitMapsFeaturesJoinsFragmentsIntoOneFile(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.json"), filepath.Join(dir, "b.json")
	writeFile(t, a, `{"schema": 2, "commit": "`+commit+`", "features": {"features/x.feature": {"packages": ["p/a"], "steps": ["s/x"]}}}`)
	writeFile(t, b, `{"schema": 2, "commit": "`+commit+`", "features": {"features/x.feature": {"packages": ["p/b"], "steps": []}}}`)
	output := filepath.Join(dir, selection.FeaturesFile)
	out, err := runMaps(t, output, "features", a, b)
	if err != nil || !strings.Contains(out, "joined 2 maps: 1 features") {
		t.Fatalf("maps features = %q, %v", out, err)
	}
	m, err := featuremap.Read(output)
	if err != nil {
		t.Fatal(err)
	}
	if x := m.Features["features/x.feature"]; !slices.Equal(x.Packages, []string{"p/a", "p/b"}) || !slices.Equal(x.Steps, []string{"s/x"}) {
		t.Errorf("joined features/x.feature = %+v", x)
	}
}

func TestUnitMapsFeaturesRefusesWhatItCannotJoin(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.json")
	writeFile(t, good, `{"schema": 2, "commit": "`+commit+`", "features": {"features/x.feature": {"packages": ["p/a"], "steps": []}}}`)
	other := filepath.Join(dir, "other.json")
	writeFile(t, other, `{"schema": 2, "commit": "`+strings.Repeat("e", 40)+`", "features": {}}`)
	output := filepath.Join(dir, "out.json")
	for name, tc := range map[string]struct {
		output string
		args   []string
		want   error
	}{
		"no output":        {"", []string{"features", good}, featuremap.ErrNoOutput},
		"missing fragment": {output, []string{"features", filepath.Join(dir, "missing.json")}, featuremap.ErrRecord},
		"two commits":      {output, []string{"features", good, other}, featuremap.ErrRecord},
		"unwritable":       {filepath.Join(dir, "missing", "out.json"), []string{"features", good}, featuremap.ErrRecord},
	} {
		if _, err := runMaps(t, tc.output, tc.args...); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
	if _, err := runMaps(t, output, "features"); !errors.Is(err, featuremap.ErrNoCommit) {
		t.Errorf("maps features without a fragment or commit = %v", err)
	}
	if _, err := runMapsWith(t, featuremap.Settings{Output: output, Commit: strings.Repeat("e", 40)}, "features", good); !errors.Is(err, featuremap.ErrRecord) {
		t.Errorf("maps features of another commit than --commit = %v", err)
	}
	loadErr := errors.New("settings")
	cmd := featuremap.NewCommand(func(*cobra.Command) (featuremap.Settings, error) { return featuremap.Settings{}, loadErr }, featuremap.Repository{})
	cmd.SetArgs([]string{"features", good})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	if err := cmd.ExecuteContext(t.Context()); !errors.Is(err, loadErr) {
		t.Errorf("maps features with failing settings = %v", err)
	}
	if out, err := runMaps(t, output); err != nil || !strings.Contains(out, "features") {
		t.Errorf("maps alone = %q, %v; want its help", out, err)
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
	out, err := runMapsWith(t, featuremap.Settings{Output: output, Commit: commit}, "reads", recordings)
	if err != nil || !strings.Contains(out, "merged the reads of 2 packages") {
		t.Fatalf("maps reads = %q, %v", out, err)
	}
	writeFile(t, filepath.Join(dir, selection.FeaturesFile), `{"schema": 2, "commit": "`+commit+`", "features": {}}`)
	m, err := selection.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if a := m.Reads["internal/a"]; !slices.Equal(a.Files, []string{"docs/x.md"}) || !slices.Equal(m.Reads["internal/b"].Dirs, []string{"docs"}) {
		t.Errorf("reads = %+v", m.Reads)
	}
	tested := func(context.Context) ([]string, error) { return []string{"internal/a", "internal/quiet"}, nil }
	if _, err := runMapsTested(t, featuremap.Settings{Output: output, Commit: commit}, tested, "reads", recordings); err != nil {
		t.Fatal(err)
	}
	// internal/b recorded reads but is no tested package, as a nested
	// fixture module's test is not, so it drops out.
	if m, err = selection.Load(dir); err != nil || len(m.Reads) != 2 || len(m.Reads["internal/quiet"].Files) != 0 ||
		!slices.Equal(m.Reads["internal/a"].Files, []string{"docs/x.md"}) {
		t.Errorf("reads with the tested packages = %+v, %v", m, err)
	}
	failing := func(context.Context) ([]string, error) { return nil, errors.New("go list failed") }
	if _, err := runMapsTested(t, featuremap.Settings{Output: output, Commit: commit}, failing, "reads", recordings); !errors.Is(err, featuremap.ErrRecord) {
		t.Errorf("a failing package list: %v", err)
	}
	for name, c := range map[string]struct {
		s    featuremap.Settings
		arg  string
		want error
	}{
		"no output":       {featuremap.Settings{Commit: commit}, recordings, featuremap.ErrNoOutput},
		"no commit":       {featuremap.Settings{Output: output}, recordings, featuremap.ErrNoCommit},
		"short commit":    {featuremap.Settings{Output: output, Commit: "abc"}, recordings, nil},
		"missing records": {featuremap.Settings{Output: output, Commit: commit}, filepath.Join(dir, "none"), nil},
		"unwritable":      {featuremap.Settings{Output: filepath.Join(dir, "none", "reads.json"), Commit: commit}, recordings, featuremap.ErrRecord},
	} {
		_, err := runMapsWith(t, c.s, "reads", c.arg)
		if err == nil || c.want != nil && !errors.Is(err, c.want) {
			t.Errorf("%s: maps reads = %v, want %v", name, err, c.want)
		}
	}
}

// A pull request's run joins its recordings with main's maps: a package
// Go's cache replayed keeps main's reads, a recorded one takes the run's,
// and a nested fixture's recording or a deleted package drops out; a
// feature the run skipped keeps main's entry and commit, a recorded one
// keeps the paths confirmed misses added, and a deleted one drops out.
func TestUnitMapsJoinTheRunsRecordingsWithMainsMaps(t *testing.T) {
	dir := t.TempDir()
	main := strings.Repeat("a", 40)
	base := filepath.Join(dir, "main")
	writeFile(t, filepath.Join(base, selection.ReadsFile), `{"schema": 2, "commit": "`+main+`", "reads": {
		"internal/replayed": {"files": ["docs/old.md"], "dirs": []},
		"internal/recorded": {"files": ["docs/stale.md"], "dirs": []},
		"internal/deleted": {"files": ["docs/x.md"], "dirs": []}}}`)
	writeFile(t, filepath.Join(base, selection.FeaturesFile), `{"schema": 2, "commit": "`+main+`", "features": {
		"features/skipped.feature": {"packages": ["p/s"], "steps": [], "commit": "`+strings.Repeat("b", 40)+`"},
		"features/recorded.feature": {"packages": ["p/old"], "steps": [], "paths": ["docs/runbooks"]},
		"features/deleted.feature": {"packages": ["p/d"], "steps": []}},
		"capabilityProfiles": {"local-machine/kubernetes-worker-execution": {"packages": ["p/k"], "commit": "`+strings.Repeat("b", 40)+`"}, "local-machine/policy-workflows": {"packages": ["p/old"]},
			"local-machine/gone": {"packages": ["p/g"]}}}`)
	recordings := filepath.Join(dir, "reads")
	writeFile(t, filepath.Join(recordings, "a-1.jsonl"), `{"package":"internal/recorded","path":"docs/new.md","kind":"file"}`+"\n"+
		`{"package":"fixture","path":"go.mod","kind":"file"}`+"\n")
	repo := featuremap.Repository{
		Tested: func(context.Context) ([]string, error) {
			return []string{"internal/replayed", "internal/recorded", "internal/new"}, nil
		},
		Features: func(context.Context) ([]string, error) {
			return []string{"features/skipped.feature", "features/recorded.feature"}, nil
		},
		Suites: func(context.Context) ([]string, error) {
			return []string{"local-machine/kubernetes-worker-execution", "local-machine/policy-workflows"}, nil
		},
	}
	reads := filepath.Join(dir, "out", selection.ReadsFile)
	if err := os.MkdirAll(filepath.Dir(reads), 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := runMapsIn(t, featuremap.Settings{Output: reads, Commit: commit, Base: base}, repo, "reads", recordings); err != nil {
		t.Fatal(err)
	}
	fragment := filepath.Join(dir, "fragment.json")
	writeFile(t, fragment, `{"schema": 2, "commit": "`+commit+`", "features": {
		"features/recorded.feature": {"packages": ["p/new"], "steps": []},
		"features/fixture.feature": {"packages": ["p/f"], "steps": []}}}`)
	suiteFragment := filepath.Join(dir, "suite.json")
	writeFile(t, suiteFragment, `{"schema": 2, "commit": "`+commit+`", "features": {}, "capabilityProfiles": {"local-machine/policy-workflows": {"packages": ["p/new"]}}}`)
	features := filepath.Join(dir, "out", selection.FeaturesFile)
	out, err := runMapsIn(t, featuremap.Settings{Output: features, Base: base}, repo, "features", fragment, suiteFragment)
	if err != nil || !strings.Contains(out, "2 features and 2 suites at "+commit+", 1 features and 1 suites recorded by this run") {
		t.Fatalf("maps features = %q, %v", out, err)
	}
	m, err := selection.Load(filepath.Dir(reads))
	if err != nil {
		t.Fatal(err)
	}
	wantReads := map[string][]string{"internal/replayed": {"docs/old.md"}, "internal/recorded": {"docs/new.md"}, "internal/new": {}}
	if len(m.Reads) != len(wantReads) {
		t.Errorf("reads = %+v, want %v", m.Reads, wantReads)
	}
	for d, files := range wantReads {
		if got := m.Reads[d].Files; !slices.Equal(got, files) {
			t.Errorf("%s reads %v, want %v", d, got, files)
		}
	}
	skipped, recorded := m.Features["features/skipped.feature"], m.Features["features/recorded.feature"]
	if len(m.Features) != 2 || skipped.Commit != strings.Repeat("b", 40) || !slices.Equal(skipped.Packages, []string{"p/s"}) ||
		recorded.Commit != commit || !slices.Equal(recorded.Packages, []string{"p/new"}) || !slices.Equal(recorded.Paths, []string{"docs/runbooks"}) {
		t.Errorf("features = %+v", m.Features)
	}
	k := m.CapabilityProfiles["local-machine/kubernetes-worker-execution"]
	p := m.CapabilityProfiles["local-machine/policy-workflows"]
	if len(m.CapabilityProfiles) != 2 || k.Commit != strings.Repeat("b", 40) || !slices.Equal(k.Packages, []string{"p/k"}) ||
		p.Commit != commit || !slices.Equal(p.Packages, []string{"p/new"}) {
		t.Errorf("capability profiles = %+v", m.CapabilityProfiles)
	}
	// A run that recorded no feature writes main's map at its own commit.
	if _, err := runMapsIn(t, featuremap.Settings{Output: features, Commit: commit, Base: base}, repo, "features"); err != nil {
		t.Fatal(err)
	}
	if m, err = selection.Load(filepath.Dir(reads)); err != nil || len(m.Features) != 2 || m.Features["features/recorded.feature"].Commit != main {
		t.Errorf("features of a run that recorded none = %+v, %v", m, err)
	}
	for name, s := range map[string]featuremap.Settings{
		"features without main's map": {Output: features, Base: filepath.Join(dir, "none")},
		"reads without main's map":    {Output: reads, Commit: commit, Base: filepath.Join(dir, "none")},
		"reads with a broken map":     {Output: reads, Commit: commit, Base: dir},
	} {
		sub := "features"
		args := []string{fragment}
		if strings.HasPrefix(name, "reads") {
			sub, args = "reads", []string{recordings}
		}
		if name == "reads with a broken map" {
			writeFile(t, filepath.Join(dir, selection.ReadsFile), "{}")
		}
		if _, err := runMapsIn(t, s, repo, append([]string{sub}, args...)...); !errors.Is(err, featuremap.ErrRecord) {
			t.Errorf("%s: %v", name, err)
		}
	}
	failing := featuremap.Repository{Features: func(context.Context) ([]string, error) { return nil, errors.New("walk failed") }}
	if _, err := runMapsIn(t, featuremap.Settings{Output: features}, failing, "features", fragment); !errors.Is(err, featuremap.ErrRecord) {
		t.Errorf("a failing feature list: %v", err)
	}
	failing = featuremap.Repository{Suites: func(context.Context) ([]string, error) { return nil, errors.New("no catalog") }}
	if _, err := runMapsIn(t, featuremap.Settings{Output: features}, failing, "features", fragment); !errors.Is(err, featuremap.ErrRecord) {
		t.Errorf("a failing Suites: %v", err)
	}
	// Without a package list, main's entries fill in every package the
	// run did not record.
	if _, err := runMapsWith(t, featuremap.Settings{Output: reads, Commit: commit, Base: base}, "reads", recordings); err != nil {
		t.Fatal(err)
	}
	if m, err = selection.Load(filepath.Dir(reads)); err != nil || len(m.Reads["internal/deleted"].Files) != 1 {
		t.Errorf("reads without a package list = %+v, %v", m, err)
	}
}

// maps fetch writes a commit's maps into a directory; maps publish rekeys
// a landed run's maps to main's commit and joins each confirmed miss's
// paths, which joining again leaves as they are.
func TestUnitMapsFetchAndPublish(t *testing.T) {
	dir := t.TempDir()
	run := filepath.Join(dir, "run")
	main := strings.Repeat("c", 40)
	older := strings.Repeat("b", 40)
	fetched := &selection.Maps{
		Commit: commit, Reads: map[string]selection.Read{"internal/a": {Files: []string{}, Dirs: []string{}}},
		Features: map[string]selection.Feature{
			"features/x.feature": {Packages: []string{"p/x"}, Steps: []string{}, Commit: commit},
			"features/y.feature": {Packages: []string{"p/y"}, Steps: []string{}, Commit: older},
		},
		CapabilityProfiles: map[string]selection.CapabilityProfile{
			"local-machine/kubernetes-worker-execution": {Packages: []string{"p/k"}, Commit: commit},
			"local-machine/policy-workflows":            {Packages: []string{"p/p"}, Commit: older},
		},
	}
	repo := featuremap.Repository{Fetch: func(_ context.Context, c string) (*selection.Maps, error) {
		if c != commit {
			return nil, errors.New("no artifact")
		}
		return fetched, nil
	}}
	if out, err := runMapsIn(t, featuremap.Settings{Output: run}, repo, "fetch", commit); err != nil || !strings.Contains(out, "fetched the maps of "+commit) {
		t.Fatalf("maps fetch = %q, %v", out, err)
	}
	for name, c := range map[string]struct {
		s    featuremap.Settings
		repo featuremap.Repository
		arg  string
		want error
	}{
		"no output":       {featuremap.Settings{}, repo, commit, featuremap.ErrNoOutput},
		"no GitHub":       {featuremap.Settings{Output: run}, featuremap.Repository{}, commit, featuremap.ErrRecord},
		"no artifact":     {featuremap.Settings{Output: run}, repo, older, featuremap.ErrRecord},
		"unwritable":      {featuremap.Settings{Output: filepath.Join(dir, "file", "x")}, repo, commit, featuremap.ErrRecord},
		"unwritable maps": {featuremap.Settings{Output: filepath.Join(dir, "x")}, featuremap.Repository{Fetch: func(context.Context, string) (*selection.Maps, error) { return &selection.Maps{Commit: "bad"}, nil }}, commit, featuremap.ErrRecord},
	} {
		if name == "unwritable" {
			writeFile(t, filepath.Join(dir, "file"), "")
		}
		if _, err := runMapsIn(t, c.s, c.repo, "fetch", c.arg); !errors.Is(err, c.want) {
			t.Errorf("fetch with %s: %v, want %v", name, err, c.want)
		}
	}
	missesFile := filepath.Join(dir, "misses.json")
	writeFile(t, missesFile, `{"schema": 1, "base": "`+older+`", "misses": [
		{"feature": "features/x.feature", "recorded": "`+commit+`", "paths": ["docs/b.md", "docs/a.md"]},
		{"feature": "features/gone.feature", "recorded": "`+commit+`", "paths": ["docs/c.md"]},
		{"feature": "features/y.feature", "recorded": "", "paths": [], "note": "no entry"}]}`)
	published := filepath.Join(dir, "published")
	s := featuremap.Settings{Output: published, Commit: main, Misses: []string{missesFile, missesFile}}
	out, err := runMapsWith(t, s, "publish", run)
	if err != nil || !strings.Contains(out, "published the maps of "+main) {
		t.Fatalf("maps publish = %q, %v", out, err)
	}
	m, err := selection.Load(published)
	if err != nil {
		t.Fatal(err)
	}
	if x, y := m.Features["features/x.feature"], m.Features["features/y.feature"]; m.Commit != main || x.Commit != main || y.Commit != older ||
		!slices.Equal(x.Paths, []string{"docs/a.md", "docs/b.md"}) || len(y.Paths) != 0 {
		t.Errorf("published = %+v", m)
	}
	if k, p := m.CapabilityProfiles["local-machine/kubernetes-worker-execution"], m.CapabilityProfiles["local-machine/policy-workflows"]; k.Commit != main || p.Commit != older {
		t.Errorf("published suites = %+v", m.CapabilityProfiles)
	}
	for name, c := range map[string]struct {
		s    featuremap.Settings
		arg  string
		want error
	}{
		"no output":  {featuremap.Settings{Commit: main}, run, featuremap.ErrNoOutput},
		"no commit":  {featuremap.Settings{Output: published}, run, featuremap.ErrNoCommit},
		"no maps":    {featuremap.Settings{Output: published, Commit: main}, filepath.Join(dir, "none"), featuremap.ErrRecord},
		"bad misses": {featuremap.Settings{Output: published, Commit: main, Misses: []string{filepath.Join(dir, "none.json")}}, run, misses.ErrInput},
		"bad commit": {featuremap.Settings{Output: published, Commit: "main"}, run, featuremap.ErrRecord},
		"unwritable": {featuremap.Settings{Output: filepath.Join(dir, "file", "x"), Commit: main}, run, featuremap.ErrRecord},
	} {
		if _, err := runMapsWith(t, c.s, "publish", c.arg); !errors.Is(err, c.want) {
			t.Errorf("publish with %s: %v, want %v", name, err, c.want)
		}
	}
}
