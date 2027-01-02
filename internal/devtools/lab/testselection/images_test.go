package testselection

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/devtools/image/runnerimage"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/repo"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// allImages are the names of every image a gate job builds, in the test selection's
// order.
func allImages() []string {
	rows := imageRows()
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.target)
	}
	return out
}

// runner is the entry name of kind's runner image.
func runner(kind string) string { return image.RunnerPrefix + kind }

// fixtureVersions is the fixture module's versions.json, which each table
// entry rewrites by replacing one string.
const fixtureVersions = "deploy/images/versions.json"

// replaceIn replaces old, which name holds, with replacement.
func replaceIn(t *testing.T, dir, name, old, replacement string) {
	t.Helper()
	raw, err := repofiles.Read(t, filepath.Join(dir, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), old) {
		t.Fatalf("%s holds no %q", name, old)
	}
	write(t, dir, name, strings.Replace(string(raw), old, replacement, 1))
}

// Each image is selected by its own inputs: a runner image by its build
// context, the runner images' shared inputs and versions.json beyond its
// revision; the server and worker images by their Dockerfiles and the
// binary they copy, the worker also by its chart and the runner image
// lock; every image by the bake file and the image tool. The capability
// profile that runs the server image follows its selection.
func TestUnitSelectionSelectsEachImageByItsInputs(t *testing.T) {
	t.Parallel()
	const revision, bumped = `"revision": 4`, `"revision": 5`
	for name, c := range map[string]struct {
		change func(t *testing.T, dir string)
		images []string
		// deployed is whether the deployed capability profile runs the
		// selected server image.
		deployed bool
	}{
		"one runner image's Dockerfile": {
			func(t *testing.T, dir string) { edit(t, dir, "deploy/images/runner-pulumi/Dockerfile") },
			[]string{runner("pulumi")},
			false,
		},
		"a tool's version in versions.json": {
			func(t *testing.T, dir string) {
				replaceIn(t, dir, fixtureVersions, `"version": "3.280.0"`, `"version": "3.281.0"`)
			},
			allImages()[2:], false,
		},
		"the revision alone": {
			func(t *testing.T, dir string) { replaceIn(t, dir, fixtureVersions, revision, bumped) },
			nil, false,
		},
		"one runner image's Dockerfile and the revision": {
			func(t *testing.T, dir string) {
				edit(t, dir, "deploy/images/runner-pulumi/Dockerfile")
				replaceIn(t, dir, fixtureVersions, revision, bumped)
			},
			[]string{runner("pulumi")},
			false,
		},
		"the runner images' contract": {
			func(t *testing.T, dir string) { edit(t, dir, "deploy/images/contract.sh") },
			allImages()[2:], false,
		},
		"a source of the server binary": {
			func(t *testing.T, dir string) { edit(t, dir, "cmd/infraweave/main.go") },
			[]string{image.TargetServer, image.TargetWorker},
			true,
		},
		"the server's Dockerfile": {
			func(t *testing.T, dir string) { edit(t, dir, "deploy/infraweave-image/server.Dockerfile") },
			[]string{image.TargetServer},
			true,
		},
		"the chart": {
			func(t *testing.T, dir string) { write(t, dir, "deploy/helm/x", "x\n") },
			[]string{image.TargetWorker},
			false,
		},
		"the runner image lock": {
			func(t *testing.T, dir string) { edit(t, dir, image.RunnerLock) },
			[]string{image.TargetWorker},
			false,
		},
		"the worker's Dockerfile": {
			func(t *testing.T, dir string) { edit(t, dir, "deploy/infraweave-image/Dockerfile") },
			[]string{image.TargetWorker},
			false,
		},
		"the bake file": {
			func(t *testing.T, dir string) { edit(t, dir, image.BakeFile) },
			allImages(), true,
		},
		"the image tool": {
			func(t *testing.T, dir string) { edit(t, dir, "internal/devtools/image/image.go") },
			allImages(), true,
		},
		"the runner images' notes": {
			func(t *testing.T, dir string) { edit(t, dir, "deploy/images/README.md") },
			nil, false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := selectionFor(t, c.change)
			if p.Everything != nil {
				t.Fatalf("everything: %+v", p.Everything)
			}
			if got, want := names(p.Images.Entries), c.images; !slices.Equal(got, want) {
				t.Errorf("images = %v; want %v", got, want)
			}
			const runs = "runs the selected server image"
			i := slices.IndexFunc(p.CapabilityProfiles.Entries, func(e Entry) bool { return e.Name == deployedServerJourneysProfileKey })
			if got := i >= 0 && slices.Contains(p.CapabilityProfiles.Entries[i].Reasons, runs); got != c.deployed {
				t.Errorf("%s %s: %v; want %v", deployedServerJourneysProfileKey, runs, got, c.deployed)
			}
		})
	}
}

// versions.json beyond its revision is an input of every runner image,
// and each says so.
func TestUnitSelectionNamesVersionsBeyondTheRevision(t *testing.T) {
	t.Parallel()
	p := selectionFor(t, func(t *testing.T, dir string) {
		replaceIn(t, dir, fixtureVersions, `"base": "alpine:3.25.0@`, `"base": "alpine:3.25.1@`)
	})
	for _, e := range p.Images.Entries {
		if !slices.Equal(e.Reasons, []string{"changed " + fixtureVersions + " beyond its revision"}) {
			t.Errorf("%s reasons = %v", e.Name, e.Reasons)
		}
	}
	if len(p.Images.Entries) != len(runnerimage.Kinds) {
		t.Errorf("images = %v; want every runner image", names(p.Images.Entries))
	}
}

// Every image the bake file declares but the -cover twins, which no gate
// job builds alone, has a row; every row names a target the bake file
// declares and a gate job; and every path a row names is in the tree, so
// an image added to the bake file cannot go unselected and a moved input
// cannot be missed.
func TestUnitEveryBakeTargetHasItsInputs(t *testing.T) {
	t.Parallel()
	if _, err := repofiles.Read(t, image.BakeFile); err != nil {
		t.Fatal(err)
	}
	targets, err := image.Targets(repofiles.Root(t))
	if err != nil {
		t.Fatal(err)
	}
	rows := imageRows()
	for _, target := range targets {
		if target.Name == image.TargetServerCover || target.Name == image.TargetWorkerCover {
			continue
		}
		if !slices.ContainsFunc(rows, func(r imageRow) bool { return r.target == target.Name }) {
			t.Errorf("no gate job builds %s: it has no row", target.Name)
		}
	}
	exists := func(p string, dir bool) {
		t.Helper()
		var err error
		if dir {
			err = repofiles.Walk(t, p, func(_ string, d fs.DirEntry, err error) error {
				switch {
				case err != nil:
					return err
				case !d.IsDir():
					return errors.New("not a directory")
				}
				return fs.SkipAll
			})
		} else {
			_, err = repofiles.Read(t, p)
		}
		if err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	for _, row := range rows {
		i := slices.IndexFunc(targets, func(target image.Target) bool { return target.Name == row.target })
		if i < 0 {
			t.Errorf("row %s names no target of %s", row.target, image.BakeFile)
			continue
		}
		if !slices.ContainsFunc(GateJobs, func(g GateJob) bool { return g.Job == row.job }) {
			t.Errorf("row %s names %s, no gate job", row.target, row.job)
		}
		files, dirs := row.inputs(&targets[i])
		for _, f := range files {
			exists(f, false)
		}
		for _, d := range dirs {
			exists(d, true)
		}
		if row.binary != "" {
			exists(row.binary, true)
		}
	}
	exists(imageToolDir, true)
	exists(runnerVersions, false)
}

// A selected runner image puts its kind's default and approved other
// versions in the matrix, in versions.json's matrix order, and nothing of
// a kind that is not selected.
func TestUnitRunnerImageMatrixHoldsTheSelectedKindsCandidates(t *testing.T) {
	t.Parallel()
	in, err := runnerimage.ReadInputs(filepath.Join("testdata", "module"))
	if err != nil {
		t.Fatal(err)
	}
	got := runnerImageMatrix(in, selects(image.TargetServer, runner("terraform")))
	want := []runnerimage.Candidate{
		{Kind: "terraform", Tag: "1.17.3-r4", ID: "terraform", Version: "1.17.3"},
		{Kind: "terraform", Tag: "1.6.6-r4", ID: "terraform-1.6.6", Version: "1.6.6"},
		{Kind: "terraform", Tag: "1.9.8-r4", ID: "terraform-1.9.8", Version: "1.9.8"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("matrix = %+v; want %+v", got, want)
	}
	var matrix []runnerimage.Candidate
	for _, c := range in.Matrix() {
		if c.Kind == "terraform" {
			matrix = append(matrix, c)
		}
	}
	if !slices.Equal(got, matrix) {
		t.Errorf("matrix = %+v; want terraform's candidates in Matrix order %+v", got, matrix)
	}
	if got := runnerImageMatrix(in, selects(image.TargetServer)); len(got) != 0 {
		t.Errorf("no runner image selected, matrix = %+v", got)
	}
}

// The test selection's runner image matrix is versions.json's, and a versions.json
// that does not read fails the test selection rather than build nothing.
func TestUnitSelectionCarriesTheRunnerImageMatrix(t *testing.T) {
	t.Parallel()
	p := selectionFor(t, func(t *testing.T, dir string) { edit(t, dir, "deploy/images/runner-pulumi/Dockerfile") })
	if got := p.RunnerImages; len(got) != 2 || got[0].ID != "pulumi" || got[1].ID != "pulumi-3.200.0" {
		t.Errorf("runner images = %+v", got)
	}
	dir, base := fixtureRepo(t)
	write(t, dir, fixtureVersions, "{}\n")
	edit(t, dir, "deploy/images/runner-pulumi/Dockerfile")
	if _, err := selector(t, dir).Selection(context.Background(), Settings{Base: base, Maps: fixtureMaps(t)}); !errors.Is(err, runnerimage.ErrRunnerImage) {
		t.Errorf("a test selection with an unreadable versions.json: %v", err)
	}
	dir, base = fixtureRepo(t)
	git(t, dir, "rm", "-q", fixtureVersions)
	if _, err := selector(t, dir).Selection(context.Background(), Settings{Base: base, Maps: fixtureMaps(t)}); !errors.Is(err, runnerimage.ErrRunnerImage) {
		t.Errorf("a test selection with versions.json deleted: %v", err)
	}
	dir, base = fixtureRepo(t)
	write(t, dir, image.BakeFile, "target \"x\" {\n  context = lower(\"x\")\n}\n")
	if _, err := selector(t, dir).Selection(context.Background(), Settings{Base: base, Maps: fixtureMaps(t)}); !errors.Is(err, image.ErrImage) {
		t.Errorf("a test selection with a bake file it cannot list: %v", err)
	}
}

// versions.json changes a runner image when any key but revision differs,
// and its revision advances only to a greater number; a document that is
// no JSON object fails.
func TestUnitVersionsChange(t *testing.T) {
	t.Parallel()
	const doc = `{"schema":1,"revision":4,"base":"alpine:3","tools":{"pulumi":{"version":"3.1.0"}},"cohorts":{}}`
	for name, c := range map[string]struct {
		head              string
		differs, advanced bool
	}{
		"equal documents":   {doc, false, false},
		"revision alone":    {strings.Replace(doc, `"revision":4`, `"revision":5`, 1), false, true},
		"a lower revision":  {strings.Replace(doc, `"revision":4`, `"revision":3`, 1), false, false},
		"a revision string": {strings.Replace(doc, `"revision":4`, `"revision":"5"`, 1), false, false},
		"no revision":       {strings.Replace(doc, `"revision":4,`, ``, 1), false, false},
		"a tool version":    {strings.Replace(doc, `"3.1.0"`, `"3.2.0"`, 1), true, false},
		"base":              {strings.Replace(doc, `alpine:3`, `alpine:4`, 1), true, false},
		"a new key":         {strings.Replace(doc, `"cohorts":{}`, `"cohorts":{},"next":1`, 1), true, false},
		"reordered keys":    {`{"cohorts":{},"tools":{"pulumi":{"version":"3.1.0"}},"base":"alpine:3","revision":9,"schema":1}`, false, true},
	} {
		differs, advanced, err := versionsChange([]byte(doc), []byte(c.head))
		if err != nil || differs != c.differs || advanced != c.advanced {
			t.Errorf("%s: differs %v, advanced %v, %v; want %v, %v", name, differs, advanced, err, c.differs, c.advanced)
		}
	}
	for name, c := range map[string]struct{ base, head string }{
		"undecodable head": {doc, "{"},
		"undecodable base": {"[]", doc},
	} {
		if _, _, err := versionsChange([]byte(c.base), []byte(c.head)); !errors.Is(err, errVersions) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Every change to the runner image recipe that the revision check could
// refuse selects a runner image, and with it the check, which the test selection
// job runs only when runner-images-any is true. A path the recipe hashes
// that no runner image's inputs hold selects every runner image; a path
// it does not hash selects none. The recipe and the check decide, not a
// copy of their rule: each table entry states whether the recipe changes, and a
// test selection that skips the check must leave a recipe the check passes.
func TestUnitEveryRecipeChangeTheCheckCouldRefuseRunsIt(t *testing.T) {
	t.Parallel()
	const revision = `"revision": 4`
	every := allImages()[2:]
	for name, c := range map[string]struct {
		change func(t *testing.T, dir string)
		// recipe is whether the change changes the recipe.
		recipe bool
		images []string
		reason string
	}{
		"a tests script inside another directory": {
			func(t *testing.T, dir string) { write(t, dir, "deploy/images/x/tests/foo.sh", "true\n") },
			true, every, "changed deploy/images/x/tests/foo.sh, which the runner image recipe hashes",
		},
		"a runner directory without a target": {
			func(t *testing.T, dir string) {
				write(t, dir, "deploy/images/runner-extra/Dockerfile", "FROM scratch\n")
			},
			true, every, "changed deploy/images/runner-extra/Dockerfile, which the runner image recipe hashes",
		},
		"a contract inside another directory": {
			func(t *testing.T, dir string) { write(t, dir, "deploy/images/x/contract.sh", "true\n") },
			true, every, "changed deploy/images/x/contract.sh, which the runner image recipe hashes",
		},
		"a versions.json inside another directory": {
			func(t *testing.T, dir string) { write(t, dir, "deploy/images/x/versions.json", "{}\n") },
			true, every, "changed deploy/images/x/versions.json, which the runner image recipe hashes",
		},
		"versions.json reformatted": {
			func(t *testing.T, dir string) { replaceIn(t, dir, fixtureVersions, revision, `"revision":  4`) },
			true, every, "changed " + fixtureVersions + " without advancing its revision",
		},
		"versions.json with a lower revision": {
			func(t *testing.T, dir string) { replaceIn(t, dir, fixtureVersions, revision, `"revision": 3`) },
			true, every, "changed " + fixtureVersions + " without advancing its revision",
		},
		"versions.json with an advanced revision": {
			func(t *testing.T, dir string) { replaceIn(t, dir, fixtureVersions, revision, `"revision": 5`) },
			true, nil, "",
		},
		"a file the recipe does not hash": {
			func(t *testing.T, dir string) { write(t, dir, "deploy/images/x/notes.txt", "x\n") },
			false, nil, "",
		},
		"a cache inside a runner directory without a target": {
			func(t *testing.T, dir string) { write(t, dir, "deploy/images/runner-extra/__pycache__/x.pyc", "x\n") },
			false, nil, "",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir, base := fixtureRepo(t)
			c.change(t, dir)
			tools := image.DefaultTools(dir)
			before, err := runnerimage.RecipeAt(context.Background(), tools, base)
			if err != nil {
				t.Fatal(err)
			}
			now, err := runnerimage.Recipe(dir)
			if err != nil {
				t.Fatal(err)
			}
			if got := before != now; got != c.recipe {
				t.Fatalf("the change changes the recipe: %v; the table entry says %v", got, c.recipe)
			}
			p, err := selector(t, dir).Selection(context.Background(), Settings{Base: base, Maps: fixtureMaps(t)})
			if err != nil {
				t.Fatal(err)
			}
			if got := names(p.Images.Entries); !slices.Equal(got, c.images) {
				t.Errorf("images = %v; want %v", got, c.images)
			}
			for _, e := range p.Images.Entries {
				if !slices.Equal(e.Reasons, []string{c.reason}) {
					t.Errorf("%s reasons = %v; want [%s]", e.Name, e.Reasons, c.reason)
				}
			}
			if values(t, p)[OutputRunnerImagesAny] == "true" {
				return
			}
			if err := runnerimage.ValidateRevision(context.Background(), tools, base); err != nil {
				t.Errorf("the test selection skips the revision check, which refuses the change: %v", err)
			}
		})
	}
}

// A versions.json the base lacks, or that does not decode at the base,
// counts as changed, so every runner image builds.
func TestUnitSelectionCountsAVersionsFileItCannotCompareAsChanged(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		base   func(t *testing.T, dir string)
		reason string
	}{
		"absent at the base": {
			func(t *testing.T, dir string) { git(t, dir, "rm", "-q", fixtureVersions) },
			"changed " + fixtureVersions + " beyond its revision",
		},
		"undecodable at the base": {
			func(t *testing.T, dir string) { write(t, dir, fixtureVersions, "{\n") },
			"changed " + fixtureVersions + ", which does not decode: versions.json: unexpected end of JSON input",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir, _ := fixtureRepo(t)
			raw, err := repofiles.Read(t, filepath.Join(dir, filepath.FromSlash(fixtureVersions)))
			if err != nil {
				t.Fatal(err)
			}
			c.base(t, dir)
			git(t, dir, "commit", "-q", "-am", "base")
			base := git(t, dir, "rev-parse", "HEAD")
			write(t, dir, fixtureVersions, string(raw))
			p, err := selector(t, dir).Selection(context.Background(), Settings{Base: base, Maps: fixtureMaps(t)})
			if err != nil {
				t.Fatal(err)
			}
			if got := names(p.Images.Entries); !slices.Equal(got, allImages()[2:]) {
				t.Errorf("images = %v; want every runner image", got)
			}
			for _, e := range p.Images.Entries {
				if !slices.Equal(e.Reasons, []string{c.reason}) {
					t.Errorf("%s reasons = %v; want [%s]", e.Name, e.Reasons, c.reason)
				}
			}
		})
	}
}

// commitChange makes change in a copy of the fixture repository and
// commits it, returning the directory and the fixture's commit.
func commitChange(t *testing.T, change func(t *testing.T, dir string)) (string, string) {
	t.Helper()
	dir, base := fixtureRepo(t)
	change(t, dir)
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "change")
	return dir, base
}

// Rebuilt names the images the change from a commit to the checked-out
// one rebuilds by the same inputs the test selection selects them by,
// with each changed path a reason rests on, and nothing for a change that
// touches none of their inputs.
func TestUnitRebuiltNamesTheImagesAChangeRebuildsAndItsPaths(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		change func(t *testing.T, dir string)
		want   []Rebuild
	}{
		"the chart": {
			func(t *testing.T, dir string) { write(t, dir, "deploy/helm/x", "x\n") },
			[]Rebuild{{Target: image.TargetWorker, Reasons: []string{"changed deploy/helm/x"}, Paths: []string{"deploy/helm/x"}}},
		},
		"a source of the server binary": {
			func(t *testing.T, dir string) { edit(t, dir, "cmd/infraweave/main.go") },
			[]Rebuild{
				{Target: image.TargetServer, Reasons: []string{"the image's binary " + module + "cmd/infraweave changed"}, Paths: []string{"cmd/infraweave/main.go"}},
				{Target: image.TargetWorker, Reasons: []string{"the image's binary " + module + "cmd/infraweave changed"}, Paths: []string{"cmd/infraweave/main.go"}},
			},
		},
		"the runner images' notes": {
			func(t *testing.T, dir string) { edit(t, dir, "deploy/images/README.md") },
			nil,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir, base := commitChange(t, c.change)
			got, err := selector(t, dir).Rebuilt(t.Context(), base)
			if err != nil {
				t.Fatal(err)
			}
			if fmt.Sprint(got) != fmt.Sprint(c.want) {
				t.Errorf("Rebuilt = %+v; want %+v", got, c.want)
			}
		})
	}
}

// Rebuilt fails, rather than naming nothing, when the base is not in the
// checkout, as in a shallow clone, or the checkout's packages do not list.
func TestUnitRebuiltFailsWithoutTheBaseOrTheImportGraph(t *testing.T) {
	t.Parallel()
	dir, base := commitChange(t, func(t *testing.T, dir string) { write(t, dir, "deploy/helm/x", "x\n") })
	if _, err := selector(t, dir).Rebuilt(t.Context(), strings.Repeat("0", 40)); err == nil || !strings.Contains(err.Error(), strings.Repeat("0", 40)) {
		t.Errorf("a base outside the checkout: %v", err)
	}
	broken := selector(t, dir)
	broken.Go = func(context.Context, string, []string, ...string) ([]byte, error) {
		return nil, errors.New("go list failed")
	}
	if _, err := broken.Rebuilt(t.Context(), base); err == nil || !strings.Contains(err.Error(), "go list failed") {
		t.Errorf("an import graph that does not load: %v", err)
	}
	if _, err := (Selector{Git: repo.Command, Dir: t.TempDir()}).Rebuilt(t.Context(), base); err == nil {
		t.Error("a directory outside a repository: no error")
	}
}
