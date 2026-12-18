package testselection

import (
	"bytes"
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/maps"
)

// history commits A, which adds CHANGELOG.md, and on it B, which edits
// internal/top, a package the server binary links; the working tree then
// edits CHANGELOG.md alone, as a release pull request on B does. It
// returns the directory, A and B.
func history(t *testing.T) (string, string, string) {
	t.Helper()
	dir, _ := fixtureRepo(t)
	write(t, dir, "CHANGELOG.md", "# Changelog\n")
	git(t, dir, "add", "CHANGELOG.md")
	git(t, dir, "commit", "-q", "-m", "A")
	a := git(t, dir, "rev-parse", "HEAD")
	edit(t, dir, "internal/top/top.go")
	git(t, dir, "commit", "-q", "-am", "B")
	b := git(t, dir, "rev-parse", "HEAD")
	edit(t, dir, "CHANGELOG.md")
	return dir, a, b
}

// selectionWith selects the working tree against base with gh answered by h.
func selectionWith(t *testing.T, dir, base string, h *hub) *Selection {
	t.Helper()
	pl := selector(t, dir)
	pl.GH = h.gh
	p, err := pl.Selection(t.Context(), Settings{Base: base})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// A release pull request opened right after B merged, before the publish
// workflow finishes: B has no published record, but the run that landed it
// tested B's tree, so the test selection diffs from B and the change to
// CHANGELOG.md selects nothing.
func TestUnitSelectionDiffsFromTheMergeBaseWhenItsLandedRunRecordedIt(t *testing.T) {
	t.Parallel()
	dir, a, b := history(t)
	merge := strings.Repeat("f", 40)
	h := newHub().publishedGH(t, a).landedGH(t, b, merge, "tree-of-"+b, 90)
	p := selectionWith(t, dir, b, h)
	if p.Base != b || p.Maps == nil || *p.Maps != b || p.Unrecorded != nil {
		t.Fatalf("sel = base %s, maps %v, unrecorded %v; want B's own record and the diff from B %s", p.Base, p.Maps, p.Unrecorded, b)
	}
	want{}.check(t, p)
	var text bytes.Buffer
	if err := p.WriteText(&text); err != nil || strings.Contains(text.String(), "no pull request run recorded") {
		t.Errorf("a test selection of a recorded base names an unrecorded one (%v):\n%s", err, text.String())
	}
}

// A merge-base no run recorded leaves the test selection at the nearest recorded
// ancestor A, so it also selects what B changed, exactly as a test selection from A
// does, and says why. Each way a commit lands without a record is one
// table entry: a direct push, a pull request merged behind main, whose run
// tested another tree, and one merged with a run that did not succeed.
func TestUnitSelectionDiffsFromTheNearestRecordWhenNoRunTestedTheMergeBase(t *testing.T) {
	t.Parallel()
	merge := strings.Repeat("f", 40)
	for name, landed := range map[string]func(t *testing.T, h *hub, b string){
		"no pull request landed it": func(*testing.T, *hub, string) {},
		"its run tested another tree": func(t *testing.T, h *hub, b string) {
			h.landedGH(t, b, merge, "tree-of-an-older-main", 90)
		},
		"its run did not succeed": func(t *testing.T, h *hub, b string) {
			h.landedGH(t, b, merge, "tree-of-"+b, 90)
			for path := range h.paths {
				if strings.Contains(path, "/runs?event=pull_request") {
					h.paths[path] = `{"workflow_runs":[{"id":90,"run_number":1,"run_attempt":1,"conclusion":"failure"},` +
						`{"id":91,"run_number":2,"run_attempt":1,"conclusion":null}]}`
				}
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir, a, b := history(t)
			h := newHub().publishedGH(t, a)
			landed(t, h, b)
			p := selectionWith(t, dir, b, h)
			if p.Everything != nil || p.Base != a || p.Maps == nil || *p.Maps != a || p.Unrecorded == nil || *p.Unrecorded != b {
				t.Fatalf("sel = everything %v, base %s, maps %v, unrecorded %v; want the diff from A %s naming B %s",
					p.Everything, p.Base, p.Maps, p.Unrecorded, a, b)
			}
			if got := partitionNames(p.Features); !slices.Equal(got, []string{"terraform", "core"}) {
				t.Errorf("parallel job partitions %v; B changed internal/top, which the server binary links", got)
			}
			fromA, err := selector(t, dir).Selection(t.Context(), Settings{Base: a, Maps: fixtureMaps(t)})
			if err != nil {
				t.Fatal(err)
			}
			for section, pair := range map[string][2][]string{
				"parallel job partitions": {partitionNames(p.Features), partitionNames(fromA.Features)},
				"capability profiles":     {names(p.CapabilityProfiles.Entries), names(fromA.CapabilityProfiles.Entries)},
				"images":                  {names(p.Images.Entries), names(fromA.Images.Entries)},
			} {
				if !slices.Equal(pair[0], pair[1]) {
					t.Errorf("%s = %v; a test selection from A selects %v", section, pair[0], pair[1])
				}
			}
			if p.FIPS.Selected != fromA.FIPS.Selected || !reflect.DeepEqual(p.Go, fromA.Go) {
				t.Errorf("fips %v and go %+v; a test selection from A: fips %v and go %+v", p.FIPS.Selected, p.Go, fromA.FIPS.Selected, fromA.Go)
			}
			line := "no pull request run recorded " + b + "; selecting from " + a + "\n"
			for _, args := range [][]string{{"--format", "text"}, {"--explain", "core"}} {
				pl := selector(t, dir)
				pl.GH = h.gh
				cmd := NewCommand(flags, pl)
				var out bytes.Buffer
				cmd.SetOut(&out)
				cmd.SetArgs(append([]string{"--base", b}, args...))
				if err := cmd.ExecuteContext(context.Background()); err != nil || !strings.HasPrefix(out.String(), line) {
					t.Errorf("test selection %v (%v):\n%s\nwant first: %s", args, err, out.String(), line)
				}
			}
		})
	}
}

// A landed record counts only on the newest LandedDepth commits: further
// back the publish workflow has long finished, so a commit there without
// a published record has none, and the test selection diffs from the nearest
// published one.
func TestUnitSelectionReadsALandedRecordOnlyNearTheMergeBase(t *testing.T) {
	t.Parallel()
	dir, a, b := history(t)
	git(t, dir, "stash", "-q")
	base := b
	for i := range selection.LandedDepth {
		write(t, dir, "notes.txt", strings.Repeat("x", i+1)+"\n")
		git(t, dir, "add", "notes.txt")
		git(t, dir, "commit", "-q", "-m", "after B")
		base = git(t, dir, "rev-parse", "HEAD")
	}
	git(t, dir, "stash", "pop", "-q")
	h := newHub().publishedGH(t, a).landedGH(t, b, strings.Repeat("f", 40), "tree-of-"+b, 90)
	p := selectionWith(t, dir, base, h)
	if p.Base != a || p.Maps == nil || *p.Maps != a || p.Unrecorded == nil || *p.Unrecorded != base {
		t.Fatalf("sel = base %s, maps %v, unrecorded %v; want the diff from A %s", p.Base, p.Maps, p.Unrecorded, a)
	}
}

// Without any record in the window the test selection selects everything, as it
// does when a lookup fails partway.
func TestUnitSelectionSelectsEverythingWithoutAnyRecord(t *testing.T) {
	t.Parallel()
	dir, _, b := history(t)
	failing := newHub()
	failing.paths["git/commits/"+b] = "<html>"
	for name, h := range map[string]*hub{"no record": newHub(), "a failing lookup": failing} {
		p := selectionWith(t, dir, b, h)
		if p.Everything == nil || p.Everything.Rule != RuleMaps || p.Unrecorded != nil {
			t.Errorf("%s: sel = everything %+v, unrecorded %v; want everything by rule %s", name, p.Everything, p.Unrecorded, RuleMaps)
		}
	}
}
