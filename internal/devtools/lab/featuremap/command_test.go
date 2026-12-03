package featuremap_test

import (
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
	cmd := featuremap.NewCommand(func(*cobra.Command) (featuremap.Settings, error) {
		return featuremap.Settings{Output: output}, nil
	})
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
	cmd := featuremap.NewCommand(func(*cobra.Command) (featuremap.Settings, error) { return featuremap.Settings{}, loadErr })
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
