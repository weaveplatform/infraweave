package plan

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

// commit stages everything and commits it, returning the commit.
func commit(t *testing.T, dir, message string) string {
	t.Helper()
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", message)
	return git(t, dir, "rev-parse", "HEAD")
}

func TestUnitMeasureReplaysProductCommits(t *testing.T) {
	dir, _ := fixtureRepo(t)
	edit(t, dir, "internal/leaf/leaf.go")
	write(t, dir, "go.mod", mustRead(t, dir, "go.mod")+"\n// edited\n")
	withModule := commit(t, dir, "feat: a product source and go.mod")
	write(t, dir, "internal/devtools/lab/localtestcontainers/localtestcontainers_test.go", "package localtestcontainers\n")
	commit(t, dir, "test: a devtools test")
	edit(t, dir, "internal/base/base.go")
	productOnly := commit(t, dir, "fix: a widely imported source")

	pl := planner(t, dir)
	m, err := pl.Measure(context.Background(), Settings{Maps: fixtureMaps(t)}, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Commits) != 2 || m.Head != productOnly || m.Commits[0].Commit != productOnly || m.Commits[1].Commit != withModule {
		t.Fatalf("rows = %+v, head %s", m.Commits, m.Head)
	}
	if m.Maps == "" || m.AllFeatures != 2 || m.AllParallelJobPartitions == 0 || m.AllCapabilityProfiles == 0 {
		t.Errorf("totals = %+v", m)
	}

	// The first row selects what the plan selects for the same edit.
	parent, err := pl.Plan(context.Background(), Settings{Base: productOnly + "^", Head: "HEAD", Maps: fixtureMaps(t)})
	if err != nil {
		t.Fatal(err)
	}
	want, partitions := countFeatures(parent)
	first := m.Commits[0]
	if first.Features != len(want) || first.Features == 0 || first.ParallelJobPartitions != len(partitions) ||
		first.ProductPaths != 1 || first.Whole != "1 features" || first.ParallelJobPartitionGrain < first.Features {
		t.Errorf("first row = %+v; the plan selects %v", first, featureNames(parent.Features))
	}
	if !strings.HasPrefix(m.Commits[1].Whole, "everything (path: changed go.mod)") || m.Commits[1].ProductPaths != 1 {
		t.Errorf("second row = %+v", m.Commits[1])
	}
	if m.Commits[1].Date == "" || m.Commits[1].Subject != "feat: a product source and go.mod" {
		t.Errorf("second row's commit = %+v", m.Commits[1])
	}

	if one, err := pl.Measure(context.Background(), Settings{Maps: fixtureMaps(t)}, 1); err != nil || len(one.Commits) != 1 {
		t.Errorf("one commit: %v, %+v", err, one)
	}
}

func mustRead(t *testing.T, dir, name string) string {
	t.Helper()
	raw, err := repofiles.Read(t, filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// A path under a product directory that is gone and belongs to no package
// counts as missing, and a commit with only such paths does not qualify.
func TestUnitMeasureCountsMissingProductPaths(t *testing.T) {
	dir, _ := fixtureRepo(t)
	write(t, dir, "internal/gone/gone.go", "package gone\n")
	commit(t, dir, "feat: add a package")
	git(t, dir, "rm", "-q", "-r", "internal/gone")
	commit(t, dir, "refactor: remove it")
	edit(t, dir, "internal/leaf/leaf.go")
	write(t, dir, "api/spec/openapi.json", "{}\n")
	commit(t, dir, "fix: an edit, and a file of no package")
	m, err := planner(t, dir).Measure(context.Background(), Settings{Maps: fixtureMaps(t)}, 30)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Commits) != 1 || m.Commits[0].Missing != 0 || m.Commits[0].ProductPaths != 1 {
		t.Errorf("rows = %+v", m.Commits)
	}
	write(t, dir, "internal/gone/other.go", "package gone\n")
	git(t, dir, "add", "-A")
	edit(t, dir, "internal/leaf/leaf.go")
	commit(t, dir, "feat: add")
	git(t, dir, "rm", "-q", "-r", "internal/gone")
	edit(t, dir, "internal/leaf/leaf.go")
	commit(t, dir, "fix: remove")
	m, err = planner(t, dir).Measure(context.Background(), Settings{Maps: fixtureMaps(t)}, 1)
	if err != nil || len(m.Commits) != 1 || m.Commits[0].Missing != 1 || m.Commits[0].ProductPaths != 1 {
		t.Errorf("rows = %+v, %v", m.Commits, err)
	}
}

func TestUnitMeasureRefusesWhatItCannotMeasure(t *testing.T) {
	dir, _ := fixtureRepo(t)
	edit(t, dir, "internal/leaf/leaf.go")
	commit(t, dir, "fix: leaf")
	ctx := context.Background()
	pl := planner(t, dir)
	for name, c := range map[string]struct {
		s       Settings
		commits int
	}{
		"no commits":      {Settings{Maps: fixtureMaps(t)}, 0},
		"not checked out": {Settings{Head: "HEAD^", Maps: fixtureMaps(t)}, 1},
		"no maps":         {Settings{Maps: t.TempDir()}, 1},
		"no gh":           {Settings{}, 1},
	} {
		if _, err := pl.Measure(ctx, c.s, c.commits); !errors.Is(err, ErrMeasure) && name != "no gh" {
			t.Errorf("%s: %v", name, err)
		} else if name == "no gh" && err == nil {
			t.Errorf("%s: measured without maps", name)
		}
	}
	if _, err := planner(t, t.TempDir()).Measure(ctx, Settings{Maps: fixtureMaps(t)}, 1); err == nil {
		t.Error("measured outside a repository")
	}
	broken := pl
	broken.Catalog = func() (*capabilityprofile.Catalog, error) { return nil, errors.New("catalog") }
	if _, err := broken.Measure(ctx, Settings{Maps: fixtureMaps(t)}, 1); err == nil {
		t.Error("measured without suite files")
	}
	failing := pl
	failing.Go = func(context.Context, string, []string, ...string) ([]byte, error) { return nil, errors.New("go list") }
	if _, err := failing.Measure(ctx, Settings{Maps: fixtureMaps(t)}, 1); !errors.Is(err, ErrMeasure) {
		t.Errorf("go list failure: %v", err)
	}
}

func TestUnitMeasureMarkdownStatesTheResult(t *testing.T) {
	for name, c := range map[string]struct {
		feature, grain int
		result         string
	}{
		"gain and median":     {40, 70, "Result: PASS"},
		"median too high":     {60, 70, "Result: FAIL"},
		"gain too small":      {45, 50, "Result: FAIL"},
		"exactly at the edge": {50, 65, "Result: PASS"},
	} {
		m := &Measurement{
			Head: "aaaaaaaaaaaa", Maps: "bbbbbbbbbbbb", Command: "infraweave-lab plan measure --commits 1",
			AllFeatures: 100, AllParallelJobPartitions: 4, AllCapabilityProfiles: 5,
			Commits: []Measured{{
				Commit: "0123456789abcdef", Date: "2026-12-01", Subject: "fix: a | b", ProductPaths: 2,
				Features: c.feature, ParallelJobPartitions: 2, ParallelJobPartitionGrain: c.grain, CapabilityProfiles: 3, FIPS: true, Whole: "3 features",
			}},
		}
		var out bytes.Buffer
		if err := m.WriteMarkdown(&out); err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(out.String()), "\n")
		if last := lines[len(lines)-1]; last != c.result {
			t.Errorf("%s: last line %q; want %q", name, last, c.result)
		}
		for _, want := range []string{"Head: `aaaaaaaaaaaa`", "Maps recorded at: `bbbbbbbbbbbb`", "| 01234567 | 2026-12-01 | fix: a \\| b | 2 |", "| yes | 3 features |"} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%s: missing %q in\n%s", name, want, out.String())
			}
		}
	}
	empty := &Measurement{}
	var out bytes.Buffer
	if err := empty.WriteMarkdown(&out); err != nil || !strings.HasSuffix(out.String(), "Result: FAIL\n") {
		t.Errorf("an empty measurement: %v\n%s", err, out.String())
	}
	if err := empty.WriteMarkdown(failingWriter{}); err == nil {
		t.Error("a failed write passed")
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestUnitMeasureSummaryCountsBuckets(t *testing.T) {
	m := &Measurement{AllFeatures: 10}
	for _, n := range []int{1, 3, 5, 6, 9} {
		m.Commits = append(m.Commits, Measured{Commit: "abcdef0123", Features: n, ParallelJobPartitionGrain: n})
	}
	f, p := m.Median()
	if f != 50 || p != 50 {
		t.Errorf("medians = %v, %v", f, p)
	}
	var out bytes.Buffer
	if err := m.WriteMarkdown(&out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "1 at or below 25% of the features, 2 at or below 50% and above 25%, 2 above 50%") ||
		!strings.Contains(out.String(), "| feature | 50.0 | 30.0 | 60.0 | 90.0 |") {
		t.Errorf("summary:\n%s", out.String())
	}
}

func TestUnitMeasureProductDirectories(t *testing.T) {
	for dir, want := range map[string]bool{
		"api": true, "cmd/infraweave": true, "pkg/sdk": true, "internal/store": true,
		"internal/devtools/lab/plan": false, "internal/devtools": false, "test/acceptance": false, "docs": false, ".": false,
	} {
		if got := inProduct(dir, true); got != want {
			t.Errorf("inProduct(%q) = %v", dir, got)
		}
	}
	if inProduct("api/spec", true) || !inProduct("api/spec", false) {
		t.Error("api counts for a package directory only when it is api itself")
	}
}

func TestUnitMeasureCommand(t *testing.T) {
	dir, _ := fixtureRepo(t)
	edit(t, dir, "internal/base/base.go")
	commit(t, dir, "fix: base")
	edit(t, dir, "internal/leaf/leaf.go")
	commit(t, dir, "fix: leaf")

	run := func(args ...string) (string, error) {
		cmd := NewCommand(flags, planner(t, dir))
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs(append([]string{"measure"}, args...))
		err := cmd.ExecuteContext(context.Background())
		return out.String(), err
	}
	out, err := run("--maps", fixtureMaps(t), "--commits", "2")
	if err != nil {
		t.Fatal(err)
	}
	rows := 0
	for l := range strings.SplitSeq(out, "\n") {
		if strings.HasPrefix(l, "| ") && len(l) > 10 && strings.Trim(l[2:10], "0123456789abcdef") == "" {
			rows++
		}
	}
	if rows != 2 || !strings.Contains(out, "Command: `infraweave-lab plan measure --commits 2`") || !strings.Contains(out, "\nResult: ") {
		t.Errorf("measure printed %d rows:\n%s", rows, out)
	}
	if _, err := run("--maps", fixtureMaps(t), "extra"); err == nil {
		t.Error("measure took an argument")
	}
	if _, err := run("--maps", fixtureMaps(t), "--head", "HEAD^"); !errors.Is(err, ErrMeasure) {
		t.Errorf("--head that is not checked out: %v", err)
	}
	cmd := NewCommand(func(*cobra.Command) (Settings, error) { return Settings{}, errors.New("settings") }, planner(t, dir))
	cmd.SetArgs([]string{"measure"})
	cmd.SetOut(&bytes.Buffer{})
	if err := cmd.Execute(); err == nil || err.Error() != "settings" {
		t.Errorf("a settings error: %v", err)
	}
	measure, _, err := cmd.Find([]string{"measure"})
	if err != nil {
		t.Fatal(err)
	}
	for name, key := range map[string]string{"commits": "plan.measure.commits", "head": "plan.head", "maps": "plan.maps"} {
		if got := measure.Flags().Lookup(name).Annotations[SettingKey]; len(got) != 1 || got[0] != key {
			t.Errorf("--%s binds %v", name, got)
		}
	}
	if def := measure.Flags().Lookup("commits").DefValue; def != "30" {
		t.Errorf("--commits defaults to %s", def)
	}
}
