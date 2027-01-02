package maps

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

const commit = "0123456789abcdef0123456789abcdef01234567"

// fixture reads the test selection's fixture read map.
func fixture(t *testing.T) []byte {
	t.Helper()
	reads, err := repofiles.Read(t, filepath.Join("internal/devtools/lab/testselection/testdata/maps", ReadsFile))
	if err != nil {
		t.Fatal(err)
	}
	return reads
}

// What internal/platform/testkit/repofiles merges from one recording job's directory is one
// source of each package it names, and the read map of those sources
// decodes with their union.
func TestUnitParseDecodesARepofilesRecordingAsASource(t *testing.T) {
	raw, err := repofiles.Read(t, "internal/platform/testkit/repofiles/testdata/reads.json")
	if err != nil {
		t.Fatal(err)
	}
	var recorded repofiles.Map
	if err := json.Unmarshal(raw, &recorded); err != nil {
		t.Fatal(err)
	}
	r := Reads{Schema: Schema, Commit: commit, Reads: map[string]Read{}}
	for pkg, p := range recorded.Reads {
		r.Reads[pkg] = Union(map[string]Source{"unit-linux": {Files: p.Files, Dirs: p.Dirs}})
	}
	if raw, err = json.Marshal(r); err != nil {
		t.Fatal(err)
	}
	m, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Reads["internal/devtools/docscheck"]; !slices.Equal(got.Files, []string{"README.md", "docs/data/features.json"}) ||
		!slices.Equal(got.Dirs, []string{RootListing, "api", "docs"}) ||
		!slices.Equal(m.Reads["internal/platform/httpkit/problem"].Files, []string{"docs/data/problems.json"}) {
		t.Errorf("reads = %+v", m.Reads)
	}
}

// The test selection reads an entry's union alone, so an entry whose files or
// directories are not exactly its sources' union is refused: one that
// lost a source's path would select less than its sources recorded.
func TestUnitParseReadsRejectsAUnionThatDiffersFromItsSources(t *testing.T) {
	entry := func(files, dirs, sources string) []byte {
		return []byte(`{"schema": 4, "commit": "` + commit + `", "reads": {"test/acceptance": {"files": ` + files + `, "dirs": ` + dirs +
			`, "sources": ` + sources + `}}}`)
	}
	sources := `{"unit-linux": {"files": ["a.yml"], "dirs": ["docs"]}, "go-acceptance-packages": {"files": ["b.json"], "dirs": ["docs/data", "."]}}`
	if _, err := ParseReads(entry(`["a.yml", "b.json"]`, `[".", "docs"]`, sources)); err != nil {
		t.Fatalf("the union of the sources: %v", err)
	}
	for name, raw := range map[string][]byte{
		"a source's file missing":       entry(`["a.yml"]`, `[".", "docs"]`, sources),
		"a file no source read":         entry(`["a.yml", "b.json", "c.md"]`, `[".", "docs"]`, sources),
		"a source's directory missing":  entry(`["a.yml", "b.json"]`, `["docs"]`, sources),
		"a covered directory kept":      entry(`["a.yml", "b.json"]`, `[".", "docs", "docs/data"]`, sources),
		"unsorted files":                entry(`["b.json", "a.yml"]`, `[".", "docs"]`, sources),
		"reads without sources":         entry(`["a.yml"]`, `[]`, `{}`),
		"a source without a name":       entry(`["a.yml"]`, `[]`, `{"": {"files": ["a.yml"], "dirs": []}}`),
		"a source's unclean file":       entry(`["a//b.yml"]`, `[]`, `{"unit-linux": {"files": ["a//b.yml"], "dirs": []}}`),
		"a source's escaping directory": entry(`[]`, `["../x"]`, `{"unit-linux": {"files": [], "dirs": ["../x"]}}`),
		"a source of another shape":     entry(`["a.yml"]`, `[]`, `{"unit-linux": {"files": ["a.yml"], "dirs": [], "sources": {}}}`),
	} {
		if _, err := ParseReads(raw); !errors.Is(err, ErrMaps) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Load reads reads.json and nothing else: a directory with only the read
// map loads, and a file beside it is not read.
func TestUnitLoadReadsTheReadMapAlone(t *testing.T) {
	m, err := Load(filepath.Join("..", "testdata", "maps"))
	if err != nil {
		t.Fatal(err)
	}
	if m.Commit != commit || !slices.Equal(m.Reads["internal/docscheck"].Dirs, []string{RootListing, ".github/workflows", "docs/diagrams"}) ||
		!slices.Equal(m.Reads["test/acceptance"].Files, []string{"docs/journeys.json"}) {
		t.Errorf("maps = %+v", m)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ReadsFile), fixture(t), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "other.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if m, err := Load(dir); err != nil || m.Commit != commit {
		t.Errorf("Load beside another file = %v, %v; want the read map alone", m, err)
	}
}

// A read map that is missing, of another schema, carries an unknown key or
// does not decode is refused; the test selection then runs everything.
func TestUnitInvalidMapsAreRefused(t *testing.T) {
	r := string(fixture(t))
	for name, c := range map[string]string{
		"schema 3":          strings.Replace(r, `"schema": 4`, `"schema": 3`, 1),
		"unknown key":       strings.Replace(r, `"schema": 4`, `"schema": 4, "extra": true`, 1),
		"features key":      strings.Replace(r, `"schema": 4`, `"schema": 4, "features": {}`, 1),
		"not JSON":          "{",
		"wrong type":        strings.Replace(r, `"schema": 4`, `"schema": "4"`, 1),
		"two values":        r + "{}",
		"short commit":      strings.ReplaceAll(r, commit, "abc"),
		"no reads":          `{"schema": 4, "commit": "` + commit + `"}`,
		"absolute read":     strings.Replace(r, `"docs/data.json"`, `"/etc/passwd"`, 1),
		"escaping read":     strings.Replace(r, `"docs/diagrams"`, `"../docs"`, 1),
		"unclean read":      strings.Replace(r, `"docs/diagrams"`, `"docs//diagrams"`, 1),
		"backslash read":    strings.Replace(r, `"docs/diagrams"`, `"docs\\\\diagrams"`, 1),
		"root read as file": strings.Replace(r, `"docs/data.json"`, `"."`, 1),
		"root package":      strings.Replace(r, `"internal/top"`, `"."`, 1),
		"parent listing":    strings.Replace(r, `"docs/diagrams"`, `".."`, 1),
	} {
		if _, err := Parse([]byte(c)); !errors.Is(err, ErrMaps) {
			t.Errorf("%s: %v", name, err)
		}
	}
	dir := t.TempDir()
	if _, err := Load(dir); !errors.Is(err, ErrMaps) || !strings.Contains(err.Error(), "reads.json is missing") {
		t.Errorf("an empty directory: %v", err)
	}
	if err := os.Mkdir(filepath.Join(dir, ReadsFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); !errors.Is(err, ErrMaps) {
		t.Errorf("an unreadable reads.json: %v", err)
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
// to its maps archive, published on main, and each such commit has a
// coverage baseline unless it is one of unbaselined. Every commit has a
// tree of its own and no pull request, so none has a landed record.
func fakeGH(artifacts map[string][]byte, calls *[]string, unbaselined ...string) GH {
	ids := map[string]string{}
	i := 0
	for c := range artifacts {
		i++
		ids[c] = string(rune('0' + i))
	}
	return func(_ context.Context, args ...string) ([]byte, error) {
		*calls = append(*calls, strings.Join(args, " "))
		path := strings.TrimPrefix(args[len(args)-1], "repos/{owner}/{repo}/")
		if strings.HasSuffix(path, "/zip") {
			for c, id := range ids {
				if strings.Contains(path, "/"+id+"/") {
					return artifacts[c], nil
				}
			}
			return nil, errors.New("404")
		}
		if c, ok := strings.CutPrefix(path, "git/commits/"); ok {
			return []byte(`{"tree":{"sha":"tree-of-` + c + `"}}`), nil
		}
		if strings.HasPrefix(path, "commits/") {
			return []byte(`[]`), nil
		}
		name, _ := strings.CutPrefix(path, "actions/artifacts?name=")
		name, _ = strings.CutSuffix(name, "&per_page=100")
		c, baseline := strings.CutPrefix(name, BaselinePrefix)
		if !baseline {
			c = strings.TrimPrefix(name, ArtifactPrefix)
		}
		if id, ok := ids[c]; ok && (!baseline || !slices.Contains(unbaselined, c)) {
			return []byte(`{"artifacts":[{"id":1000,"name":"` + name + `","expired":true,` + onMain + `},` +
				`{"id":` + id + `,"name":"` + name + `","expired":false,` + onMain + `}]}`), nil
		}
		return []byte(`{"artifacts":[]}`), nil
	}
}

// onMain is the workflow_run of an artifact a run on main of the
// repository uploaded.
const onMain = `"workflow_run":{"id":70,"repository_id":1,"head_repository_id":1,"head_branch":"main"}`

func TestUnitFetchTakesTheNewestRecordedAncestor(t *testing.T) {
	reads := fixture(t)
	other := strings.Repeat("b", 40)
	var calls []string
	gh := fakeGH(map[string][]byte{commit: archive(t, map[string][]byte{ReadsFile: reads})}, &calls)
	m, err := Fetch(context.Background(), gh, []string{other, commit, strings.Repeat("c", 40)})
	if err != nil || m.Commit != commit {
		t.Fatalf("Fetch = %v, %v", m, err)
	}
	if len(calls) != 6 || !strings.Contains(calls[0], "name=selection-maps-"+other) ||
		!strings.HasSuffix(calls[2], "commits/"+other+"/pulls") ||
		!strings.Contains(calls[4], "name=coverage-baseline-"+commit) || !strings.HasSuffix(calls[5], "/zip") {
		t.Errorf("calls %q", calls)
	}
	calls = nil
	if _, err := Fetch(context.Background(), gh, []string{other}); !errors.Is(err, ErrMaps) || !strings.Contains(err.Error(), "first-parent ancestors") {
		t.Errorf("no artifact: %v", err)
	}
}

// The artifact is reads.json alone: one that holds any other file, another
// map or a stray file, is refused rather than read in part.
func TestUnitFetchRefusesAnArtifactWithAnotherFile(t *testing.T) {
	reads := fixture(t)
	for name, files := range map[string]map[string][]byte{
		"another map":  {ReadsFile: reads, "other.json": []byte(`{"schema":4}`)},
		"a stray file": {ReadsFile: reads, "extra.txt": nil},
	} {
		var calls []string
		_, err := Fetch(t.Context(), fakeGH(map[string][]byte{commit: archive(t, files)}, &calls), []string{commit})
		if !errors.Is(err, ErrMaps) || !strings.Contains(err.Error(), "beside reads.json") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUnitFetchFailures(t *testing.T) {
	reads := fixture(t)
	var calls []string
	for name, gh := range map[string]GH{
		"no login": func(context.Context, ...string) ([]byte, error) { return nil, errors.New("gh auth login") },
		"listing":  func(context.Context, ...string) ([]byte, error) { return []byte("<html>"), nil },
		"download": func(_ context.Context, args ...string) ([]byte, error) {
			if strings.HasSuffix(args[len(args)-1], "/zip") {
				return nil, errors.New("410")
			}
			if strings.Contains(args[len(args)-1], "name=") {
				return []byte(`{"artifacts":[{"id":1,"name":"` + strings.TrimSuffix(strings.SplitN(args[len(args)-1], "name=", 2)[1], "&per_page=100") + `",` + onMain + `}]}`), nil
			}
			return nil, errors.New("unexpected " + args[len(args)-1])
		},
		"not a zip":       fakeGH(map[string][]byte{commit: []byte("zip")}, &calls),
		"empty archive":   fakeGH(map[string][]byte{commit: archive(t, map[string][]byte{})}, &calls),
		"undecodable map": fakeGH(map[string][]byte{commit: archive(t, map[string][]byte{ReadsFile: []byte("{")})}, &calls),
		"another commit": fakeGH(map[string][]byte{commit: archive(t, map[string][]byte{
			ReadsFile: []byte(strings.ReplaceAll(string(reads), commit, strings.Repeat("d", 40))),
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
	reads := fixture(t)
	newer := strings.Repeat("b", 40)
	var calls []string
	gh := fakeGH(map[string][]byte{
		newer:  archive(t, map[string][]byte{ReadsFile: []byte(strings.ReplaceAll(string(reads), commit, newer))}),
		commit: archive(t, map[string][]byte{ReadsFile: reads}),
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
