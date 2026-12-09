package maps

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/test/repofiles"
)

const commit = "0123456789abcdef0123456789abcdef01234567"

// fixture reads the plan's fixture maps.
func fixture(t *testing.T) (reads, features []byte) {
	t.Helper()
	dir := "internal/devtools/lab/plan/testdata/maps"
	var err error
	if reads, err = repofiles.Read(t, filepath.Join(dir, ReadsFile)); err != nil {
		t.Fatal(err)
	}
	if features, err = repofiles.Read(t, filepath.Join(dir, FeaturesFile)); err != nil {
		t.Fatal(err)
	}
	return reads, features
}

func TestUnitParseDecodesTheRepofilesReadsFixture(t *testing.T) {
	recorded, err := repofiles.Read(t, "test/repofiles/testdata/reads.json")
	if err != nil {
		t.Fatal(err)
	}
	_, features := fixture(t)
	m, err := Parse(recorded, features)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Reads["internal/devtools/docscheck"]; !slices.Equal(got.Files, []string{"README.md", "docs/data/features.json"}) ||
		!slices.Equal(got.Dirs, []string{RootListing, "api", "docs"}) ||
		!slices.Equal(m.Reads["internal/platform/httpkit/problem"].Files, []string{"docs/data/problems.json"}) {
		t.Errorf("reads = %+v", m.Reads)
	}
}

func TestUnitLoadDecodesTheFixtureMaps(t *testing.T) {
	m, err := Load(filepath.Join("..", "testdata", "maps"))
	if err != nil {
		t.Fatal(err)
	}
	if m.Commit != commit || !slices.Equal(m.Reads["internal/docscheck"].Dirs, []string{RootListing, "docs/diagrams"}) ||
		!slices.Equal(m.Features["features/policies/check.feature"].Steps, []string{"example.com/fixture/test/acceptance/steps/policies"}) {
		t.Errorf("maps = %+v", m)
	}
	// A feature entry without a commit was recorded by the run that wrote
	// the map; paths are what confirmed misses joined.
	if f := m.Features["features/policies/check.feature"]; f.Commit != commit || len(f.Paths) != 0 {
		t.Errorf("an entry without a commit = %+v", f)
	}
	if f := m.Features["features/stacks/create.feature"]; f.Commit != commit || !slices.Equal(f.Paths, []string{"docs/runbooks"}) {
		t.Errorf("an entry with missed paths = %+v", f)
	}
	// A capability profile entry without a commit was recorded by the same run.
	if s := m.CapabilityProfiles["local-machine/policy-workflows"]; s.Commit != commit || !slices.Equal(s.Packages, []string{"example.com/fixture/internal/store"}) ||
		len(m.CapabilityProfiles) != 3 {
		t.Errorf("capability profiles = %+v", m.CapabilityProfiles)
	}
}

// A map that is missing, of another schema, carries an unknown key, does
// not decode, or names another commit is refused; the plan then runs
// everything.
func TestUnitInvalidMapsAreRefused(t *testing.T) {
	reads, features := fixture(t)
	r, f := string(reads), string(features)
	for name, c := range map[string][2]string{
		"reads schema":        {strings.Replace(r, `"schema": 2`, `"schema": 1`, 1), f},
		"features schema":     {r, strings.Replace(f, `"schema": 2`, `"schema": 0`, 1)},
		"unknown key":         {strings.Replace(r, `"schema": 2`, `"schema": 2, "extra": true`, 1), f},
		"not JSON":            {"{", f},
		"wrong type":          {r, strings.Replace(f, `"schema": 2`, `"schema": "2"`, 1)},
		"two values":          {r + "{}", f},
		"two commits":         {r, strings.Replace(f, commit, strings.Repeat("a", 40), 1)},
		"short commit":        {strings.ReplaceAll(r, commit, "abc"), f},
		"features commit":     {r, strings.ReplaceAll(f, commit, "HEAD")},
		"no reads":            {`{"schema": 2, "commit": "` + commit + `"}`, f},
		"no features":         {r, `{"schema": 2, "commit": "` + commit + `"}`},
		"absolute read":       {strings.Replace(r, `"docs/data.json"`, `"/etc/passwd"`, 1), f},
		"escaping read":       {strings.Replace(r, `"docs/diagrams"`, `"../docs"`, 1), f},
		"unclean read":        {strings.Replace(r, `"docs/diagrams"`, `"docs//diagrams"`, 1), f},
		"backslash read":      {strings.Replace(r, `"docs/diagrams"`, `"docs\\\\diagrams"`, 1), f},
		"root read as file":   {strings.Replace(r, `"docs/data.json"`, `"."`, 1), f},
		"root package":        {strings.Replace(r, `"internal/top"`, `"."`, 1), f},
		"parent listing":      {strings.Replace(r, `"docs/diagrams"`, `".."`, 1), f},
		"not a feature path":  {r, strings.Replace(f, `"features/vcs/lab.feature"`, `"features/vcs/lab.txt"`, 1)},
		"not a suite name":    {r, strings.Replace(f, `"local-machine/policy-workflows": {`, `"Local-machine/policy-workflows": {`, 1)},
		"a bare suite name":   {r, strings.Replace(f, `"local-machine/policy-workflows": {`, `"policy-workflows": {`, 1)},
		"a nested suite name": {r, strings.Replace(f, `"local-machine/policy-workflows": {`, `"local-machine/policy-workflows/x": {`, 1)},
		"short suite commit":  {r, strings.Replace(f, `"local-machine/policy-workflows": {`, `"local-machine/policy-workflows": {"commit": "abc",`, 1)},
		"short entry commit": {r, strings.Replace(f, `"`+commit+`",
      "paths"`, `"abc",
      "paths"`, 1)},
		"escaping path": {r, strings.Replace(f, `"docs/runbooks"`, `"../runbooks"`, 1)},
		"absolute path": {r, strings.Replace(f, `"docs/runbooks"`, `"/docs/runbooks"`, 1)},
	} {
		if _, err := Parse([]byte(c[0]), []byte(c[1])); !errors.Is(err, ErrMaps) {
			t.Errorf("%s: %v", name, err)
		}
	}
	dir := t.TempDir()
	if _, err := Load(dir); !errors.Is(err, ErrMaps) || !strings.Contains(err.Error(), "reads.json is missing") {
		t.Errorf("an empty directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, ReadsFile), reads, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); !errors.Is(err, ErrMaps) || !strings.Contains(err.Error(), "features.json is missing") {
		t.Errorf("no features.json: %v", err)
	}
	if err := os.Mkdir(filepath.Join(dir, FeaturesFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); !errors.Is(err, ErrMaps) {
		t.Errorf("an unreadable features.json: %v", err)
	}
}

func archive(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, raw := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(raw); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// fakeGH serves artifact listings and downloads: artifacts maps a commit
// to its maps archive, and each such commit has a coverage baseline unless
// it is one of unbaselined.
func fakeGH(artifacts map[string][]byte, calls *[]string, unbaselined ...string) GH {
	ids := map[string]string{}
	i := 0
	for c := range artifacts {
		i++
		ids[c] = string(rune('0' + i))
	}
	return func(_ context.Context, args ...string) ([]byte, error) {
		*calls = append(*calls, strings.Join(args, " "))
		if strings.HasSuffix(args[len(args)-1], "/zip") {
			for c, id := range ids {
				if strings.Contains(args[len(args)-1], "/"+id+"/") {
					return artifacts[c], nil
				}
			}
			return nil, errors.New("404")
		}
		var name string
		baseline := false
		for _, a := range args {
			if n, ok := strings.CutPrefix(a, "name="+ArtifactPrefix); ok {
				name = n
			}
			if n, ok := strings.CutPrefix(a, "name="+BaselinePrefix); ok {
				name, baseline = n, true
			}
		}
		if id, ok := ids[name]; ok && (!baseline || !slices.Contains(unbaselined, name)) {
			return []byte(`{"artifacts":[{"id":1000,"expired":true},{"id":` + id + `,"expired":false}]}`), nil
		}
		return []byte(`{"artifacts":[]}`), nil
	}
}

func TestUnitFetchTakesTheNewestRecordedAncestor(t *testing.T) {
	reads, features := fixture(t)
	other := strings.Repeat("b", 40)
	var calls []string
	gh := fakeGH(map[string][]byte{commit: archive(t, map[string][]byte{ReadsFile: reads, FeaturesFile: features, "extra.txt": nil})}, &calls)
	m, err := Fetch(context.Background(), gh, []string{other, commit, strings.Repeat("c", 40)})
	if err != nil || m.Commit != commit {
		t.Fatalf("Fetch = %v, %v", m, err)
	}
	if len(calls) != 4 || !strings.Contains(calls[0], "name=selection-maps-"+other) ||
		!strings.Contains(calls[2], "name=coverage-baseline-"+commit) || !strings.HasSuffix(calls[3], "/zip") {
		t.Errorf("calls %q", calls)
	}
	calls = nil
	if _, err := Fetch(context.Background(), gh, []string{other}); !errors.Is(err, ErrMaps) || !strings.Contains(err.Error(), "first-parent ancestors") {
		t.Errorf("no artifact: %v", err)
	}
}

func TestUnitFetchFailures(t *testing.T) {
	reads, features := fixture(t)
	var calls []string
	for name, gh := range map[string]GH{
		"no login": func(context.Context, ...string) ([]byte, error) { return nil, errors.New("gh auth login") },
		"listing":  func(context.Context, ...string) ([]byte, error) { return []byte("<html>"), nil },
		"download": func(_ context.Context, args ...string) ([]byte, error) {
			if strings.HasSuffix(args[len(args)-1], "/zip") {
				return nil, errors.New("410")
			}
			return []byte(`{"artifacts":[{"id":1}]}`), nil
		},
		"not a zip":          fakeGH(map[string][]byte{commit: []byte("zip")}, &calls),
		"incomplete archive": fakeGH(map[string][]byte{commit: archive(t, map[string][]byte{ReadsFile: reads})}, &calls),
		"undecodable map":    fakeGH(map[string][]byte{commit: archive(t, map[string][]byte{ReadsFile: reads, FeaturesFile: []byte("{")})}, &calls),
		"another commit": fakeGH(map[string][]byte{commit: archive(t, map[string][]byte{
			ReadsFile:    []byte(strings.ReplaceAll(string(reads), commit, strings.Repeat("d", 40))),
			FeaturesFile: []byte(strings.ReplaceAll(string(features), commit, strings.Repeat("d", 40))),
		})}, &calls),
	} {
		if _, err := Fetch(context.Background(), gh, []string{commit}); !errors.Is(err, ErrMaps) {
			t.Errorf("%s: %v", name, err)
		}
	}
	gh := Command(t.TempDir())
	if _, err := gh(context.Background(), "no-such-gh-command"); err == nil {
		t.Error("a failing gh passed")
	}
}

func TestUnitFetchSkipsMapsWithoutABaseline(t *testing.T) {
	reads, features := fixture(t)
	newer := strings.Repeat("b", 40)
	var calls []string
	gh := fakeGH(map[string][]byte{
		newer: archive(
			t,
			map[string][]byte{ReadsFile: []byte(strings.ReplaceAll(string(reads), commit, newer)), FeaturesFile: []byte(strings.ReplaceAll(string(features), commit, newer))},
		),
		commit: archive(t, map[string][]byte{ReadsFile: reads, FeaturesFile: features}),
	}, &calls, newer)
	if m, err := Fetch(t.Context(), gh, []string{newer, commit}); err != nil || m.Commit != commit {
		t.Fatalf("Fetch = %v, %v; want the older commit, the newer having maps and no baseline", m, err)
	}
	if _, err := Fetch(t.Context(), gh, []string{newer}); !errors.Is(err, ErrMaps) || !strings.Contains(err.Error(), BaselinePrefix) {
		t.Errorf("maps without a baseline: %v", err)
	}
	failing := func(ctx context.Context, args ...string) ([]byte, error) {
		if strings.Contains(strings.Join(args, " "), "name="+BaselinePrefix) {
			return nil, errors.New("rate limited")
		}
		return gh(ctx, args...)
	}
	if _, err := Fetch(t.Context(), failing, []string{commit}); !errors.Is(err, ErrMaps) || !strings.Contains(err.Error(), "rate limited") {
		t.Errorf("a failing baseline listing: %v", err)
	}
}
