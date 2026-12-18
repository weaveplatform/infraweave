package testselection

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/maps"
)

func TestUnitClassOf(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		changed []string
		want    string
	}{
		"release-please's files":              {[]string{".release-please-manifest.json", "CHANGELOG.md"}, ClassReleaseOnly},
		"the worker chart is no release file": {[]string{"CHANGELOG.md", "deploy/helm/infraweave-workers/Chart.yaml"}, ""},
		"the changelog alone":                 {[]string{"CHANGELOG.md"}, ClassReleaseOnly},
		"documentation and a root readme":     {[]string{"README.md", "docs/testing/README.md"}, ClassDocumentationOnly},
		"documentation and the changelog":     {[]string{"CHANGELOG.md", "docs/x.md"}, ClassDocumentationOnly},
		"documentation and Go code":           {[]string{"docs/x.md", "internal/a/a.go"}, ""},
		"markdown below the root, not docs/":  {[]string{"deploy/README.md"}, ""},
		"a root file that is not markdown":    {[]string{"docs/x.md", "go.mod"}, ""},
		"a path named like docs":              {[]string{"docsite/x.md"}, ""},
		"no path":                             {nil, ""},
	} {
		if got := classOf(c.changed); got != c.want {
			t.Errorf("%s: classOf(%v) = %q, want %q", name, c.changed, got, c.want)
		}
	}
}

// The test selection marks a pull request whose head branch release-please opened,
// from --head-ref or GITHUB_HEAD_REF, and the mark selects nothing.
func TestUnitSelectionMarksAReleasePullRequest(t *testing.T) {
	dir, base := fixtureRepo(t)
	for ref, marked := range map[string]bool{"release-please--branches--main": true, "feat/x": false, "": false} {
		p, err := selector(t, dir).Selection(context.Background(), Settings{Base: base, Maps: fixtureMaps(t), HeadRef: ref})
		if err != nil {
			t.Fatal(err)
		}
		if p.ReleasePullRequest != marked {
			t.Errorf("head ref %q: releasePullRequest = %v, want %v", ref, p.ReleasePullRequest, marked)
		}
		want{}.check(t, p)
	}

	t.Setenv(headRefVariable, "release-please--branches--main")
	out, err := runSelection(t, dir, "--base", base, "--maps", fixtureMaps(t))
	if err != nil || !strings.Contains(out, `"releasePullRequest": true`) {
		t.Errorf("select-tests with %s set (%v):\n%s", headRefVariable, err, out)
	}
	out, err = runSelection(t, dir, "--base", base, "--maps", fixtureMaps(t), "--head-ref", "feat/x")
	if err != nil || !strings.Contains(out, `"releasePullRequest": false`) {
		t.Errorf("select-tests --head-ref feat/x (%v):\n%s", err, out)
	}
}

// readMaps writes a read map recorded at fixtureCommit in which each
// package directory of reads read the files and directories given, as
// unit-linux recorded them, and returns its directory.
func readMaps(t *testing.T, reads map[string]selection.Source) string {
	t.Helper()
	r := selection.Reads{Schema: selection.Schema, Commit: fixtureCommit, Reads: map[string]selection.Read{}}
	for dir, s := range reads {
		r.Reads[dir] = selection.Union(map[string]selection.Source{"unit-linux": s})
	}
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	if err := os.WriteFile(filepath.Join(out, selection.ReadsFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return out
}

// selectionWithMaps selects change against the fixture module and the read map
// in maps.
func selectionWithMaps(t *testing.T, maps string, change func(t *testing.T, dir string)) *Selection {
	t.Helper()
	dir, base := fixtureRepo(t)
	change(t, dir)
	p, err := selector(t, dir).Selection(context.Background(), Settings{Base: base, Maps: maps})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// The documentation tree is read by the repository-wide tests of
// docscheck alone, which the unit jobs skip, so the docscheck package's
// recorded reads hold none of it, and the only other readers are of the
// files they name. A change to a document then selects no Go test, no
// feature, no capability profile and no check, and the run records
// nothing: the docs check, which always runs, is all it runs.
func TestUnitSelectionSelectsNothingForDocumentation(t *testing.T) {
	t.Parallel()
	maps := readMaps(t, map[string]selection.Source{
		"internal/docscheck": {Files: []string{}, Dirs: []string{}},
		"internal/top":       {Files: []string{"docs/data.json"}, Dirs: []string{}},
		"test/acceptance":    {Files: []string{"docs/journeys.json"}, Dirs: []string{}},
	})
	for name, change := range map[string]func(t *testing.T, dir string){
		"a new document":     func(t *testing.T, dir string) { write(t, dir, "docs/a.md", "a\n") },
		"an edited document": func(t *testing.T, dir string) { edit(t, dir, "docs/guide.md") },
		"a document and a readme": func(t *testing.T, dir string) {
			write(t, dir, "docs/a.md", "a\n")
			edit(t, dir, "README.md")
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := selectionWithMaps(t, maps, change)
			want{}.check(t, p)
			if p.Go.Tests.Mode != TestsNone || len(p.Go.Tests.Packages) != 0 || len(p.Go.Tests.Systems) != 0 || p.Go.Tests.Acceptance {
				t.Errorf("go tests = %+v; want mode none", p.Go.Tests)
			}
			if p.Records != (Records{}) {
				t.Errorf("records = %+v; want none", p.Records)
			}
			if p.Class != ClassDocumentationOnly {
				t.Errorf("class = %q, want %s", p.Class, ClassDocumentationOnly)
			}
		})
	}

	// A docscheck whose repository-wide tests ran in the unit jobs would
	// record the walk of docs/, and every document would select it.
	walked := readMaps(t, map[string]selection.Source{"internal/docscheck": {Files: []string{}, Dirs: []string{"docs"}}})
	p := selectionWithMaps(t, walked, func(t *testing.T, dir string) { write(t, dir, "docs/a.md", "a\n") })
	if p.Go.Tests.Mode != TestsPackages || !slices.Equal(p.Go.Tests.Packages, []string{"./internal/docscheck"}) {
		t.Errorf("a recorded walk of docs/: go tests = %+v; want internal/docscheck in mode packages", p.Go.Tests)
	}
}

// A change only recorded reads match runs the packages that read it, on
// Linux, with go-acceptance-packages when one of them has TestAcc tests, and
// records reads but no coverage; a change in a package's directory runs
// every package on every system. The unsafe direction is a reading
// package left out, or a change to Go code narrowed to readers.
func TestUnitSelectionRunsOnlyThePackagesThatReadAChangedFile(t *testing.T) {
	t.Parallel()
	maps := readMaps(t, map[string]selection.Source{
		"internal/docscheck": {Files: []string{}, Dirs: []string{"docs/diagrams"}},
		"internal/top":       {Files: []string{"docs/data.json"}, Dirs: []string{}},
		"internal/store":     {Files: []string{"docs/data.json", "docs/store.json"}, Dirs: []string{}},
	})
	for name, c := range map[string]struct {
		change     func(t *testing.T, dir string)
		packages   []string
		acceptance bool
	}{
		"read by one package": {
			func(t *testing.T, dir string) { edit(t, dir, "docs/diagrams/flow.drawio.svg") }, []string{"./internal/docscheck"}, false,
		},
		"read by a package with TestAcc tests": {
			func(t *testing.T, dir string) { write(t, dir, "docs/store.json", "{}\n") }, []string{"./internal/store"}, true,
		},
		"read by two packages": {
			func(t *testing.T, dir string) { edit(t, dir, "docs/data.json") }, []string{"./internal/store", "./internal/top"}, true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := selectionWithMaps(t, maps, c.change)
			want{goJobs: "tests"}.check(t, p)
			tests := p.Go.Tests
			if tests.Mode != TestsPackages || !slices.Equal(tests.Packages, c.packages) || !slices.Equal(tests.Systems, []string{"linux"}) ||
				tests.Acceptance != c.acceptance {
				t.Errorf("go tests = %+v; want %v on linux in mode packages, acceptance %v", tests, c.packages, c.acceptance)
			}
			if p.Records != (Records{Reads: true}) {
				t.Errorf("records = %+v; want reads alone", p.Records)
			}
		})
	}

	p := selectionWithMaps(t, maps, func(t *testing.T, dir string) {
		edit(t, dir, "docs/data.json")
		edit(t, dir, "internal/lonely/lonely.go")
	})
	tests := p.Go.Tests
	if tests.Mode != TestsAll || !slices.Equal(tests.Packages, []string{"./..."}) ||
		!slices.Equal(tests.Systems, []string{"linux", "darwin", "windows"}) || !tests.Acceptance {
		t.Errorf("a Go change: go tests = %+v; want every package on the three systems", tests)
	}
	if p.Records != (Records{Coverage: true, Reads: true}) {
		t.Errorf("a Go change: records = %+v; want coverage and reads", p.Records)
	}
	var b bytes.Buffer
	if err := p.WriteText(&b); err != nil || !strings.Contains(b.String(), "    mode all: ./... on linux, darwin, windows; go-acceptance-packages true\n") {
		t.Errorf("the text test selection (%v) lacks the tests' mode:\n%s", err, b.String())
	}
}
