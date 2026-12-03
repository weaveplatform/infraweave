package featuremap_test

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/featuremap"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/plan/maps"
)

func TestUnitJoinRefusesAFeatureThatCoversNoPackage(t *testing.T) {
	covered := &selection.Features{Schema: 1, Commit: commit, Features: map[string]selection.Feature{
		"features/a.feature": {Packages: []string{"p/a"}, Steps: []string{}},
	}}
	empty := &selection.Features{Schema: 1, Commit: commit, Features: map[string]selection.Feature{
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
	return runMapsTested(t, s, nil, args...)
}

func runMapsTested(t *testing.T, s featuremap.Settings, tested featuremap.Tested, args ...string) (string, error) {
	t.Helper()
	cmd := featuremap.NewCommand(func(*cobra.Command) (featuremap.Settings, error) {
		return s, nil
	}, tested)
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
	writeFile(t, a, `{"schema": 1, "commit": "`+commit+`", "features": {"features/x.feature": {"packages": ["p/a"], "steps": ["s/x"]}}}`)
	writeFile(t, b, `{"schema": 1, "commit": "`+commit+`", "features": {"features/x.feature": {"packages": ["p/b"], "steps": []}}}`)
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
	writeFile(t, good, `{"schema": 1, "commit": "`+commit+`", "features": {"features/x.feature": {"packages": ["p/a"], "steps": []}}}`)
	other := filepath.Join(dir, "other.json")
	writeFile(t, other, `{"schema": 1, "commit": "`+strings.Repeat("e", 40)+`", "features": {}}`)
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
	if _, err := runMaps(t, output, "features"); err == nil {
		t.Error("maps features without a fragment succeeded")
	}
	loadErr := errors.New("settings")
	cmd := featuremap.NewCommand(func(*cobra.Command) (featuremap.Settings, error) { return featuremap.Settings{}, loadErr }, nil)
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
	writeFile(t, filepath.Join(dir, selection.FeaturesFile), `{"schema": 1, "commit": "`+commit+`", "features": {}}`)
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
	if m, err = selection.Load(dir); err != nil || len(m.Reads) != 3 || len(m.Reads["internal/quiet"].Files) != 0 ||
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
