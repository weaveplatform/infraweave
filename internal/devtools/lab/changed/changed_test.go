package changed_test

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/changed"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/graph"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/maps"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

const (
	passCommit = "1111111111111111111111111111111111111111"
	runsPath   = "repos/{owner}/{repo}/actions/workflows/nightly.yml/runs"
)

var errFake = errors.New("fake failure")

// world is what the fakes answer: the workflow's runs and their jobs, the
// pass's artifacts, the changed paths, go list's output and the test selection.
type world struct {
	runs      string
	jobs      map[int64]string
	artifacts string
	archive   []byte
	changed   []string
	goList    string
	sel       *testselection.Selection

	ghErr, catErr, diffErr, goErr, selectionErr, artifactsErr, zipErr error
	ghCalls                                                           []string

	// root, catalog, graph and reads are what a capability profile's
	// inputs derive from.
	root                                    string
	catalog                                 *capabilityprofile.Catalog
	graph                                   *graph.Graph
	reads                                   *selection.Maps
	catalogErr, graphErr, rootErr, readsErr error
}

func (w *world) tools() changed.Tools {
	return changed.Tools{
		RunID: "30",
		GH: func(_ context.Context, args ...string) ([]byte, error) {
			call := strings.Join(args, " ")
			w.ghCalls = append(w.ghCalls, call)
			switch {
			case strings.Contains(call, runsPath):
				return []byte(w.runs), w.ghErr
			case len(args) == 2 && strings.HasSuffix(args[1], "/zip"):
				return w.archive, w.zipErr
			case strings.HasSuffix(args[3], "/artifacts"):
				return []byte(w.artifacts), w.artifactsErr
			}
			for id, jobs := range w.jobs {
				if args[3] == fmt.Sprintf("repos/{owner}/{repo}/actions/runs/%d/jobs", id) {
					return []byte(jobs), nil
				}
			}
			return nil, fmt.Errorf("unexpected gh %s", call)
		},
		Git: func(_ context.Context, args ...string) (string, error) {
			if args[0] == "cat-file" {
				return "", w.catErr
			}
			return strings.Join(w.changed, "\x00") + "\x00", w.diffErr
		},
		Go: func(_ context.Context, _ ...string) ([]byte, error) {
			return []byte(w.goList), w.goErr
		},
		Selection: func(_ context.Context, base string) (*testselection.Selection, error) {
			if base != passCommit {
				return nil, fmt.Errorf("test selection from %s", base)
			}
			return w.sel, w.selectionErr
		},
		Catalog:  func() (*capabilityprofile.Catalog, error) { return w.catalog, w.catalogErr },
		Graph:    func(context.Context) (*graph.Graph, error) { return w.graph, w.graphErr },
		Checkout: func() (string, error) { return w.root, w.rootErr },
		Reads:    func(context.Context) (*selection.Maps, error) { return w.reads, w.readsErr },
	}
}

// passing is a world whose run 20 passed postgres-next on passCommit,
// after the deciding run 30 and run 25, which failed one of its legs.
func passing() *world {
	return &world{
		runs: `{"workflow_runs": [
			{"id": 30, "head_branch": "main", "head_sha": "3333333333333333333333333333333333333333", "html_url": "https://example.test/runs/30"},
			{"id": 25, "head_branch": "main", "head_sha": "2222222222222222222222222222222222222222", "html_url": "https://example.test/runs/25"},
			{"id": 20, "head_branch": "main", "head_sha": "` + passCommit + `", "html_url": "https://example.test/runs/20"}]}`,
		jobs: map[int64]string{
			25: `{"jobs": [{"name": "postgres-next (core)", "conclusion": "success"}, {"name": "postgres-next (native)", "conclusion": "failure"}]}`,
			20: `{"jobs": [{"name": "changed since the last pass", "conclusion": "success"},
				{"name": "postgres-next (core)", "conclusion": "success"}, {"name": "postgres-next (native)", "conclusion": "success"},
				{"name": "postgres-nextgen", "conclusion": "failure"}]}`,
		},
		sel: &testselection.Selection{Features: testselection.FeaturesSection{ParallelJobPartitions: []testselection.Entry{
			{Name: "core", Reasons: []string{"changed test/acceptance/features/core/a.feature, which places a gherkin feature scenario here"}},
		}}},
	}
}

// storeList is go list's output for ./internal/store/pg: the package, its
// dependency in internal/platform/sql, a standard library package and a
// package of another module.
const storeList = `{"ImportPath": "example/internal/store/pg", "Dir": "/repo/internal/store/pg", "Module": {"Main": true, "Dir": "/repo"},
	"GoFiles": ["pg.go"], "TestGoFiles": ["pg_test.go"], "EmbedFiles": ["migrations/0001.sql"]}
{"ImportPath": "example/internal/platform/sql", "Dir": "/repo/internal/platform/sql", "Module": {"Main": true, "Dir": "/repo"},
	"GoFiles": ["sql.go"]}
{"ImportPath": "fmt", "Dir": "/goroot/src/fmt", "GoFiles": ["print.go"]}
{"ImportPath": "example.org/pgx", "Dir": "/mod/pgx", "Module": {"Main": false, "Dir": "/mod/pgx"}, "GoFiles": ["pgx.go"]}
{"ImportPath": "example/outside", "Dir": "/elsewhere", "Module": {"Main": true, "Dir": "/repo"}, "GoFiles": ["x.go"]}
`

func settings() changed.Settings {
	return changed.Settings{Workflow: "nightly.yml", Job: "postgres-next", Packages: []string{"./internal/store/pg"}}
}

func TestUnitLastPassIsTheNewestRunInWhichEveryLegOfTheJobPassed(t *testing.T) {
	w := passing()
	pass, err := changed.LastPass(t.Context(), w.tools().GH, "nightly.yml", "postgres-next", "30")
	if err != nil || pass == nil || pass.Run != 20 || pass.Commit != passCommit || pass.URL != "https://example.test/runs/20" {
		t.Fatalf("LastPass = %+v, %v; want run 20", pass, err)
	}
	if !strings.Contains(w.ghCalls[0], "-f branch=main -f status=completed -f per_page=100") {
		t.Errorf("the runs are listed as %q", w.ghCalls[0])
	}
	for _, call := range w.ghCalls {
		if strings.Contains(call, "runs/30/jobs") {
			t.Error("the deciding run was searched for its own pass")
		}
	}
}

func TestUnitAJobWithNoPassOrNoLookupRuns(t *testing.T) {
	for name, w := range map[string]*world{
		"no pass":        {runs: `{"workflow_runs": [{"id": 5, "head_branch": "main"}]}`, jobs: map[int64]string{5: `{"jobs": [{"name": "postgres-next (core)", "conclusion": "skipped"}]}`}},
		"no job":         {runs: `{"workflow_runs": [{"id": 5, "head_branch": "main"}]}`, jobs: map[int64]string{5: `{"jobs": []}`}},
		"runs fail":      {ghErr: errFake},
		"runs undecoded": {runs: "not json"},
		"jobs fail":      {runs: `{"workflow_runs": [{"id": 6, "head_branch": "main"}]}`},
		"jobs undecoded": {runs: `{"workflow_runs": [{"id": 5, "head_branch": "main"}]}`, jobs: map[int64]string{5: "not json"}},
	} {
		d, err := changed.Run(t.Context(), settings(), w.tools())
		if err != nil || !d.Run || d.Pass != nil || len(d.Reasons) != 1 {
			t.Errorf("%s: %+v, %v; want a run without a pass", name, d, err)
		}
	}
}

func TestUnitNothingCoveredChangedSinceTheLastPassSkips(t *testing.T) {
	w := passing()
	w.changed = []string{"docs/testing/README.md", "internal/store/other.go", "fmt/print.go", "elsewhere/x.go"}
	w.goList = storeList
	s := settings()
	s.Paths = []string{"test/deps/images.go", "deploy/"}
	s.ParallelJobPartitions = []string{"runs"}
	d, err := changed.Run(t.Context(), s, w.tools())
	if err != nil || d.Run || d.Pass == nil || d.Pass.Run != 20 || len(d.Reasons) != 0 {
		t.Errorf("Decide = %+v, %v; want nothing to run", d, err)
	}
}

func TestUnitEachCoveredChangeRuns(t *testing.T) {
	for name, c := range map[string]struct {
		changed []string
		edit    func(*changed.Settings, *world)
		want    string
	}{
		"path":            {[]string{"test/deps/images.go"}, func(s *changed.Settings, _ *world) { s.Paths = []string{"test/deps/*.go"} }, "changed test/deps/images.go"},
		"tree":            {[]string{"deploy/images/a", "deploy/images/b", "deploy/c", "deploy/d"}, func(s *changed.Settings, _ *world) { s.Paths = []string{"deploy/"} }, "and 1 more"},
		"source":          {[]string{"internal/store/pg/pg.go"}, nil, "changed internal/store/pg/pg.go, inputs of ./internal/store/pg"},
		"dependency":      {[]string{"internal/platform/sql/sql.go"}, nil, "internal/platform/sql/sql.go"},
		"test":            {[]string{"internal/store/pg/pg_test.go"}, nil, "pg_test.go"},
		"embedded":        {[]string{"internal/store/pg/migrations/0001.sql"}, nil, "0001.sql"},
		"deleted go file": {[]string{"internal/store/pg/gone.go"}, nil, "gone.go"},
		"testdata":        {[]string{"internal/store/pg/testdata/rows.json"}, nil, "testdata/rows.json"},
		"go.sum":          {[]string{"go.sum"}, nil, "changed go.sum"},
		"parallel job partition": {
			nil, func(s *changed.Settings, _ *world) { s.ParallelJobPartitions = []string{"core"} },
			"the test selection from its last pass selects parallel job partition core",
		},
		"everything": {nil, func(s *changed.Settings, w *world) {
			s.ParallelJobPartitions = []string{"runs"}
			w.sel = &testselection.Selection{Everything: &testselection.Everything{Rule: testselection.RulePath, Detail: "go.mod changed"}}
		}, "selects everything (path: go.mod changed)"},
	} {
		w := passing()
		w.changed, w.goList = c.changed, storeList
		s := settings()
		if c.edit != nil {
			c.edit(&s, w)
		}
		d, err := changed.Run(t.Context(), s, w.tools())
		if err != nil || !d.Run || len(d.Reasons) != 1 || !strings.Contains(d.Reasons[0], c.want) {
			t.Errorf("%s: %+v, %v; want a run naming %q", name, d, err, c.want)
		}
	}
}

// A job of named parallel job partitions runs when the test selection from its last
// pass selects one of them, whatever that test selection holds for the others, and
// skips when it selects none of them.
func TestUnitPartitionsMatchASelectedParallelJobPartition(t *testing.T) {
	for name, c := range map[string]struct {
		partitions []string
		want       []string
	}{
		"selected":     {[]string{"runs", "core"}, []string{"the test selection from its last pass selects parallel job partition core"}},
		"not selected": {[]string{"runs", "terraform"}, nil},
	} {
		w := passing()
		w.changed = []string{"test/acceptance/features/core/a.feature"}
		s := settings()
		s.Packages, s.ParallelJobPartitions = nil, c.partitions
		d, err := changed.Run(t.Context(), s, w.tools())
		if err != nil || d.Run != (c.want != nil) || !slices.Equal(d.Reasons, c.want) {
			t.Errorf("%s: %+v, %v; want reasons %q", name, d, err, c.want)
		}
	}
}

// inputsArchive is a zip of the one file inputs-<job> holds.
func inputsArchive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for name, body := range files {
		f, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestUnitInputsRunOnlyWhenTheyDifferFromTheLastPasss(t *testing.T) {
	inputs := filepath.Join(t.TempDir(), "indexes.json")
	if err := os.WriteFile(inputs, []byte(`{"terraform": "1.15.0"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	listing := `{"artifacts": [{"id": 7, "expired": true}, {"id": 8, "expired": false}]}`
	for name, c := range map[string]struct {
		w    func(*world)
		file string
		want string
	}{
		"same": {func(w *world) {
			w.archive = inputsArchive(t, map[string]string{"indexes.json": `{"terraform": "1.15.0"}`})
		}, inputs, ""},
		"differ": {func(w *world) {
			w.archive = inputsArchive(t, map[string]string{"indexes.json": `{"terraform": "1.16.0"}`})
		}, inputs, "differ"},
		"unread":    {nil, filepath.Join(t.TempDir(), "missing.json"), "could not be read"},
		"no list":   {func(w *world) { w.artifactsErr = errFake }, inputs, "could not be listed"},
		"bad list":  {func(w *world) { w.artifacts = "not json" }, inputs, "artifact listing"},
		"none kept": {func(w *world) { w.artifacts = `{"artifacts": [{"id": 7, "expired": true}]}` }, inputs, "kept no inputs-vendors-upstream"},
		"no zip":    {func(w *world) { w.zipErr = errFake }, inputs, "could not be downloaded"},
		"not a zip": {func(w *world) { w.archive = []byte("not a zip") }, inputs, "holds one file"},
		"two files": {func(w *world) { w.archive = inputsArchive(t, map[string]string{"a": "", "b": ""}) }, inputs, "holds one file, not 2"},
	} {
		w := passing()
		w.jobs[20] = `{"jobs": [{"name": "vendors-upstream", "conclusion": "success"}]}`
		w.artifacts = listing
		if c.w != nil {
			c.w(w)
		}
		s := changed.Settings{Workflow: "nightly.yml", Job: "vendors-upstream", Inputs: c.file}
		d, err := changed.Run(t.Context(), s, w.tools())
		if err != nil || d.Run != (c.want != "") || c.want != "" && !strings.Contains(strings.Join(d.Reasons, "; "), c.want) {
			t.Errorf("%s: %+v, %v; want %q", name, d, err, c.want)
		}
	}
}

func TestUnitWhatCannotBeComparedRuns(t *testing.T) {
	for name, c := range map[string]struct {
		edit func(*changed.Settings, *world)
		want string
	}{
		"commit missing":  {func(_ *changed.Settings, w *world) { w.catErr = errFake }, "lacks its last pass's commit " + passCommit},
		"diff fails":      {func(_ *changed.Settings, w *world) { w.diffErr = errFake }, "the diff from its last pass failed"},
		"go list fails":   {func(_ *changed.Settings, w *world) { w.goErr = errFake }, "go list of ./internal/store/pg failed"},
		"go list garbled": {func(_ *changed.Settings, w *world) { w.goList = "{" }, "printed what does not decode"},
		"test selection fails": {func(s *changed.Settings, w *world) {
			s.Packages, s.ParallelJobPartitions, w.selectionErr = nil, []string{"runs"}, errFake
		}, "the test selection from its last pass failed"},
	} {
		w := passing()
		s := settings()
		c.edit(&s, w)
		d, err := changed.Run(t.Context(), s, w.tools())
		if err != nil || !d.Run || d.Pass == nil || !strings.Contains(strings.Join(d.Reasons, "; "), c.want) {
			t.Errorf("%s: %+v, %v; want a run naming %q", name, d, err, c.want)
		}
	}
}

func TestUnitSettingsMustNameAJobAndWhatItCovers(t *testing.T) {
	for name, s := range map[string]changed.Settings{
		"no workflow":   {Job: "stress", Paths: []string{"a"}},
		"no job":        {Workflow: "nightly.yml", Paths: []string{"a"}},
		"nothing":       {Workflow: "nightly.yml", Job: "stress"},
		"bad pattern":   {Workflow: "nightly.yml", Job: "stress", Paths: []string{"a/["}},
		"absolute":      {Workflow: "nightly.yml", Job: "stress", Paths: []string{"/etc/"}},
		"empty pattern": {Workflow: "nightly.yml", Job: "stress", Paths: []string{""}},
	} {
		if _, err := changed.Run(t.Context(), s, passing().tools()); !errors.Is(err, changed.ErrSettings) {
			t.Errorf("%s: %v, want ErrSettings", name, err)
		}
	}
}

// A job named by its hosting environment, capability profile and
// dimension is one job across profiles: postgres=next finds the newest
// run in which every such leg passed, and a run recorded under the names
// that led with the job's id does not count.
func TestUnitLastPassFindsAJobByTheDimensionInItsName(t *testing.T) {
	const (
		core   = "local-machine · product-feature-acceptance · postgres=next · parallel-job-partition=core"
		native = "local-machine · go-acceptance-packages · postgres=next"
	)
	w := &world{
		runs: `{"workflow_runs": [
			{"id": 40, "head_branch": "main", "head_sha": "4444444444444444444444444444444444444444", "html_url": "https://example.test/runs/40"},
			{"id": 30, "head_branch": "main", "head_sha": "3333333333333333333333333333333333333333", "html_url": "https://example.test/runs/30"},
			{"id": 20, "head_branch": "main", "head_sha": "` + passCommit + `", "html_url": "https://example.test/runs/20"}]}`,
		jobs: map[int64]string{
			40: `{"jobs": [{"name": "` + core + `", "conclusion": "success"}, {"name": "` + native + `", "conclusion": "failure"}]}`,
			30: `{"jobs": [{"name": "changed since the last pass", "conclusion": "success"},
				{"name": "` + core + `", "conclusion": "success"}, {"name": "` + native + `", "conclusion": "success"},
				{"name": "local-machine · product-feature-acceptance · stress=true · parallel-job-partition=runs", "conclusion": "failure"}]}`,
			20: `{"jobs": [{"name": "postgres-next (core)", "conclusion": "success"}, {"name": "postgres-next (native)", "conclusion": "success"}]}`,
		},
	}
	pass, err := changed.LastPass(t.Context(), w.tools().GH, "nightly.yml", "postgres=next", "")
	if err != nil || pass == nil || pass.Run != 30 {
		t.Fatalf("LastPass(postgres=next) = %+v, %v; want run 30, the newest in which every leg passed", pass, err)
	}
	w.jobs[30] = `{"jobs": []}`
	if pass, err := changed.LastPass(t.Context(), w.tools().GH, "nightly.yml", "postgres=next", ""); err != nil || pass != nil {
		t.Errorf("LastPass(postgres=next) = %+v, %v; want none, as the run under the former names holds no leg named by the dimension", pass, err)
	}
	if pass, err := changed.LastPass(t.Context(), w.tools().GH, "nightly.yml", "postgres-next", ""); err != nil || pass == nil || pass.Run != 20 {
		t.Errorf("LastPass(postgres-next) = %+v, %v; want run 20", pass, err)
	}
}
