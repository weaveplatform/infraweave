package baseline_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/baseline"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/maps"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

const (
	awsJourneys   = "capability-profile/aws/deployed-server-journeys"
	azureJourneys = "capability-profile/azure/deployed-server-journeys"
	hostedVCS     = "capability-profile/local-machine/vcs-provider-integration"
	policy        = "capability-profile/local-machine/policy-workflows"
)

// mainTree has two profiles of cloud hosting environments and one of
// hosted version control providers, which run on main alone, and one a pull
// request runs.
var mainTree = baseline.Tree{
	CapabilityProfiles: []string{
		"aws/deployed-server-journeys", "azure/deployed-server-journeys", "local-machine/vcs-provider-integration", "local-machine/policy-workflows",
	},
	MainOnly: []string{"aws/deployed-server-journeys", "azure/deployed-server-journeys", "local-machine/vcs-provider-integration"},
}

// commitN is the nth commit of a linear main.
func commitN(n int) string { return fmt.Sprintf("%040x", n+0xc0) }

// contributor is one run of a contributing workflow and the baselines it
// uploaded.
type contributor struct {
	workflow, commit string
	baselines        [][]byte
}

// hub serves main's published baselines and its contributors' runs, the
// newest first. A commit without a published baseline has no record.
type hub struct {
	published map[string][]byte
	runs      []contributor
}

func (h *hub) gh(_ context.Context, args ...string) ([]byte, error) {
	path := strings.TrimPrefix(args[len(args)-1], "repos/{owner}/{repo}/")
	var id, run int
	for i, c := range slices.Sorted(maps.Keys(h.published)) {
		onMain := `"expired":false,"workflow_run":{"id":70,"repository_id":1,"head_repository_id":1,"head_branch":"main"}`
		for offset, prefix := range []string{selection.ArtifactPrefix, selection.BaselinePrefix} {
			if path == "actions/artifacts?name="+prefix+c+"&per_page=100" {
				return fmt.Appendf(nil, `{"artifacts":[{"id":%d,"name":"%s",%s}]}`, 1000+2*i+offset, prefix+c, onMain), nil
			}
		}
		if path == fmt.Sprintf("actions/artifacts/%d/zip", 1001+2*i) {
			return h.published[c], nil
		}
	}
	for _, w := range selection.Contributors {
		if path != fmt.Sprintf("actions/workflows/%s/runs?branch=main&per_page=%d", w, selection.ContributionRuns) {
			continue
		}
		var runs []string
		for i, r := range h.runs {
			if r.workflow == w {
				runs = append(runs, fmt.Sprintf(`{"id":%d,"head_sha":"%s","head_branch":"main","repository":{"id":1},"head_repository":{"id":1}}`, i, r.commit))
			}
		}
		return []byte(`{"workflow_runs":[` + strings.Join(runs[:min(len(runs), selection.ContributionRuns)], ",") + `]}`), nil
	}
	if n, _ := fmt.Sscanf(path, "actions/runs/%d/artifacts?per_page=100&page=1", &run); n == 1 {
		var artifacts []string
		for i := range h.runs[run].baselines {
			artifacts = append(artifacts, fmt.Sprintf(`{"id":%d,"name":"%s","expired":false}`, 100*run+i, selection.BaselinePrefix+h.runs[run].commit+"-coverage"))
		}
		return []byte(`{"artifacts":[` + strings.Join(artifacts, ",") + `]}`), nil
	}
	if n, _ := fmt.Sscanf(path, "actions/artifacts/%d/zip", &id); n == 1 && id < 1000 {
		return h.runs[id/100].baselines[id%100], nil
	}
	switch {
	case strings.HasPrefix(path, "actions/artifacts?name="):
		return []byte(`{"artifacts":[]}`), nil
	case strings.HasPrefix(path, "git/commits/"):
		return []byte(`{"tree":{"sha":"tree-of-` + strings.TrimPrefix(path, "git/commits/") + `"}}`), nil
	case strings.HasPrefix(path, "commits/"):
		return []byte(`[]`), nil
	}
	return nil, errors.New("HTTP 404: " + path)
}

// at is main checked out at its nth commit.
func (h *hub) at(n int) baseline.Main {
	return baseline.Main{
		Layout: layout(nil), Tree: mainTree, GH: h.gh,
		Ancestry: func(context.Context) ([]string, error) {
			var out []string
			for i := n; i >= 0; i-- {
				out = append(out, commitN(i))
			}
			return out, nil
		},
	}
}

// recorded is the baseline a run on commit made of entries alone, each
// with the packages its run covered.
func recorded(t *testing.T, bin, commit string, entries map[string][]string) string {
	t.Helper()
	run := t.TempDir()
	for name, packages := range entries {
		id := strings.ReplaceAll(strings.TrimPrefix(name, baseline.CapabilityProfilePrefix), "/", "-")
		runCovered(t, bin, filepath.Join(run, "cover-"+id), packages...)
	}
	out := filepath.Join(t.TempDir(), "recorded")
	if _, err := baseline.Merge(t.Context(), options("", run, commit, out, mainTree)); err != nil {
		t.Fatal(err)
	}
	return out
}

// zipped is dir as an artifact downloads.
func zipped(t *testing.T, dir string) []byte {
	t.Helper()
	files := map[string]string{}
	if err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := repofiles.Read(t, p)
		rel, relErr := filepath.Rel(dir, p)
		files[filepath.ToSlash(rel)] = string(raw)
		return errors.Join(err, relErr)
	}); err != nil {
		t.Fatal(err)
	}
	return archive(t, files)
}

func contribute(t *testing.T, dir string, m baseline.Main) (string, *baseline.Contributed) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "out")
	r, err := baseline.Contribute(t.Context(), dir, out, m)
	if err != nil {
		t.Fatal(err)
	}
	b, err := baseline.Load(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := baseline.Check(out, b.Commit); err != nil {
		t.Fatal(err)
	}
	return out, r
}

// holds fails unless the baseline in dir holds exactly the entries of want,
// each recorded at its commit.
func holds(t *testing.T, dir string, want map[string]string) {
	t.Helper()
	b, err := baseline.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for name, e := range b.Entries {
		got[name] = e.Commit
	}
	if !maps.Equal(got, want) {
		t.Errorf("the baseline holds %v; want %v", got, want)
	}
}

// covers are the packages under example.com/cov/ the entry name of the
// baseline in dir covers.
func covers(t *testing.T, dir, name string) string {
	t.Helper()
	var out []string
	for _, p := range covered(t, filepath.Join(dir, baseline.EntriesDir, filepath.FromSlash(name)), filepath.Join(dir, baseline.MetaDir)) {
		if short, ok := strings.CutPrefix(p, "example.com/cov/"); ok {
			out = append(out, short)
		}
	}
	return strings.Join(out, "")
}

func TestUnitAPushThatLandedDuringACloudRunGetsItsCoverage(t *testing.T) {
	bin := coverBinary(t)
	h := &hub{runs: []contributor{{
		workflow: "cloud-hosting-environments.yml", commit: commitN(1),
		baselines: [][]byte{zipped(t, recorded(t, bin, commitN(1), map[string][]string{awsJourneys: {"a"}, policy: {"c"}}))},
	}}}
	second := recorded(t, bin, commitN(2), map[string][]string{policy: {"b"}})
	out, r := contribute(t, second, h.at(2))
	holds(t, out, map[string]string{awsJourneys: commitN(1), policy: commitN(2)})
	if got := covers(t, out, awsJourneys); got != "a" {
		t.Errorf("the cloud entry covers %q; want the run's a", got)
	}
	if !maps.Equal(r.MainOnly, map[string]string{awsJourneys: commitN(1)}) {
		t.Errorf("reported %v", r.MainOnly)
	}

	// The next push builds on that baseline, whose entry stays once the run
	// is too old to be read.
	h.runs = nil
	out, _ = contribute(t, out, h.at(3))
	holds(t, out, map[string]string{awsJourneys: commitN(1), policy: commitN(2)})
}

func TestUnitTwoCloudsThatFinishTogetherBothCount(t *testing.T) {
	bin := coverBinary(t)
	run := func(entry string, packages ...string) contributor {
		return contributor{
			workflow: "cloud-hosting-environments.yml", commit: commitN(1),
			baselines: [][]byte{zipped(t, recorded(t, bin, commitN(1), map[string][]string{entry: packages}))},
		}
	}
	h := &hub{runs: []contributor{run(awsJourneys, "a"), run(azureJourneys, "b"), run(awsJourneys, "c")}}
	main := recorded(t, bin, commitN(1), map[string][]string{policy: {"b"}})
	out, _ := contribute(t, main, h.at(1))
	want := map[string]string{awsJourneys: commitN(1), azureJourneys: commitN(1), policy: commitN(1)}
	holds(t, out, want)
	if aws, azure := covers(t, out, awsJourneys), covers(t, out, azureJourneys); aws != "ac" || azure != "b" {
		t.Errorf("aws covers %q and azure %q; want both aws runs' ac and azure's b", aws, azure)
	}

	// Reading the same runs again adds nothing.
	files := func(dir string) (n int) {
		_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, _ error) error {
			if !d.IsDir() {
				n++
			}
			return nil
		})
		return n
	}
	again, _ := contribute(t, out, h.at(1))
	holds(t, again, want)
	if covers(t, again, awsJourneys) != "ac" || files(again) != files(out) {
		t.Errorf("a second reading leaves %d files covering %q; want %d", files(again), covers(t, again, awsJourneys), files(out))
	}
}

// Order is the commits' on main: a run that started earlier can finish, and
// be listed, after one of a newer commit.
func TestUnitAnOlderCommitsCoverageNeverReplacesANewerOnes(t *testing.T) {
	bin := coverBinary(t)
	entry := func(n int, packages ...string) map[string][]string { return map[string][]string{awsJourneys: packages} }
	contribution := func(n int, packages ...string) contributor {
		return contributor{
			workflow: "cloud-hosting-environments.yml", commit: commitN(n),
			baselines: [][]byte{zipped(t, recorded(t, bin, commitN(n), entry(n, packages...)))},
		}
	}
	for name, test := range map[string]struct {
		base []string // the entry main holds, of commit 2
		runs []contributor
		want map[string]string
		aws  string
	}{
		"an older run that covers no more": {
			base: []string{"a", "b"}, runs: []contributor{contribution(1, "a")},
			want: map[string]string{awsJourneys: commitN(2)}, aws: "ab",
		},
		"an older run that covers more": {
			base: []string{"a"}, runs: []contributor{contribution(1, "a", "b")},
			want: map[string]string{awsJourneys: commitN(2), awsJourneys + "@" + commitN(1): commitN(1)}, aws: "a",
		},
		"a newer run that covers as much": {
			base: []string{"a"}, runs: []contributor{contribution(1, "a"), contribution(3, "a", "c")},
			want: map[string]string{awsJourneys: commitN(3)}, aws: "ac",
		},
		"a newer run that covers less": {
			base: []string{"a", "b"}, runs: []contributor{contribution(3, "a")},
			want: map[string]string{awsJourneys: commitN(3), awsJourneys + "@" + commitN(2): commitN(2)}, aws: "a",
		},
		"a run of a commit main moved to since": {
			base: []string{"a"}, runs: []contributor{contribution(5, "a", "c")},
			want: map[string]string{awsJourneys: commitN(2)}, aws: "a",
		},
	} {
		h := &hub{runs: test.runs}
		out, _ := contribute(t, recorded(t, bin, commitN(2), entry(2, test.base...)), h.at(4))
		t.Log(name)
		holds(t, out, test.want)
		if got := covers(t, out, awsJourneys); got != test.aws {
			t.Errorf("%s: the entry covers %q; want %q", name, got, test.aws)
		}
	}
}

// Coverage only of files changed since its commit says nothing about the
// checked-out tree, so it is no reason to keep an older part.
func TestUnitAnOlderPartOfChangedFilesAloneGoes(t *testing.T) {
	bin := coverBinary(t)
	h := &hub{runs: []contributor{{
		workflow: "cloud-hosting-environments.yml", commit: commitN(1),
		baselines: [][]byte{zipped(t, recorded(t, bin, commitN(1), map[string][]string{awsJourneys: {"a", "b"}}))},
	}}}
	m := h.at(2)
	m.Layout = layout(map[string][]string{commitN(1): {"b/b.go", "main.go"}})
	out, _ := contribute(t, recorded(t, bin, commitN(2), map[string][]string{awsJourneys: {"a"}}), m)
	holds(t, out, map[string]string{awsJourneys: commitN(2)})
}

func TestUnitADeletedProfilesCoverageIsNotContributed(t *testing.T) {
	bin := coverBinary(t)
	h := &hub{runs: []contributor{{
		workflow: "vcs-provider-integration.yml", commit: commitN(1),
		baselines: [][]byte{zipped(t, recorded(t, bin, commitN(1), map[string][]string{awsJourneys: {"a"}, hostedVCS: {"b"}}))},
	}}}
	m := h.at(2)
	m.Tree = baseline.Tree{CapabilityProfiles: []string{"local-machine/vcs-provider-integration"}, MainOnly: []string{"local-machine/vcs-provider-integration"}}
	out, _ := contribute(t, recorded(t, bin, commitN(2), map[string][]string{policy: {"b"}}), m)
	holds(t, out, map[string]string{hostedVCS: commitN(1), policy: commitN(2)})
}

// A change of the baseline's schema leaves contributions of the older one
// among the newest runs; they are named, not read.
func TestUnitAContributionOfAnotherSchemaIsSkippedByName(t *testing.T) {
	bin := coverBinary(t)
	h := &hub{runs: []contributor{{
		workflow: "cloud-hosting-environments.yml", commit: commitN(1),
		baselines: [][]byte{archive(t, map[string]string{baseline.File: `{"schema": 2, "suites": {}}`})},
	}}}
	out, r := contribute(t, recorded(t, bin, commitN(2), map[string][]string{policy: {"b"}}), h.at(2))
	holds(t, out, map[string]string{policy: commitN(2)})
	if len(r.Skipped) != 1 || !strings.Contains(r.Skipped[0], "run 0") {
		t.Errorf("skipped %v; want the run named", r.Skipped)
	}
}

func TestUnitContributeFailsRatherThanLoseCoverage(t *testing.T) {
	bin := coverBinary(t)
	dir := recorded(t, bin, commitN(2), map[string][]string{awsJourneys: {"a"}})
	whole := zipped(t, recorded(t, bin, commitN(1), map[string][]string{awsJourneys: {"b"}}))
	run := contributor{workflow: "cloud-hosting-environments.yml", commit: commitN(1), baselines: [][]byte{whole}}
	broken := errors.New("HTTP 502")
	for name, spoil := range map[string]func(*hub, *baseline.Main){
		"an unreadable archive": func(h *hub, _ *baseline.Main) { h.runs[0].baselines[0] = []byte("zip") },
		"an undecodable baseline": func(h *hub, _ *baseline.Main) {
			h.runs[0].baselines[0] = archive(t, map[string]string{baseline.File: "{"})
		},
		"a failing listing": func(_ *hub, m *baseline.Main) {
			m.GH = func(context.Context, ...string) ([]byte, error) { return nil, broken }
		},
		"a failing download": func(h *hub, m *baseline.Main) {
			m.GH = func(ctx context.Context, args ...string) ([]byte, error) {
				if strings.HasSuffix(args[len(args)-1], "/zip") {
					return nil, broken
				}
				return h.gh(ctx, args...)
			}
		},
		"a checkout without its history": func(_ *hub, m *baseline.Main) {
			m.Ancestry = func(context.Context) ([]string, error) { return nil, broken }
		},
		"unreadable history of a part": func(_ *hub, m *baseline.Main) {
			m.Changed = func(context.Context, string) ([]string, error) { return nil, broken }
		},
	} {
		h := &hub{runs: []contributor{{workflow: run.workflow, commit: run.commit, baselines: slices.Clone(run.baselines)}}}
		m := h.at(2)
		spoil(h, &m)
		if _, err := baseline.Contribute(t.Context(), dir, filepath.Join(t.TempDir(), "out"), m); err == nil {
			t.Errorf("%s passes", name)
		}
	}
	if _, err := baseline.Contribute(t.Context(), t.TempDir(), t.TempDir(), (&hub{}).at(2)); !errors.Is(err, baseline.ErrBaseline) {
		t.Errorf("no baseline: %v", err)
	}
	full := t.TempDir()
	writeFile(t, filepath.Join(full, "x"), "")
	if _, err := baseline.Contribute(t.Context(), dir, full, (&hub{}).at(2)); !errors.Is(err, baseline.ErrBaseline) {
		t.Errorf("a full output directory: %v", err)
	}
}

// The publish of a commit rekeys what the landed run recorded; the cloud
// tested its own commit, and renaming it would rank it above runs of
// commits between the two.
func TestUnitPublishKeepsTheCommitAMainOnlyRunTested(t *testing.T) {
	bin := coverBinary(t)
	out := filepath.Join(t.TempDir(), "published")
	if err := baseline.Publish(recorded(t, bin, commitN(1), map[string][]string{awsJourneys: {"a"}, policy: {"b"}}), out, commitN(2), mainTree); err != nil {
		t.Fatal(err)
	}
	holds(t, out, map[string]string{awsJourneys: commitN(1), policy: commitN(2)})
}

// A run that selects everything produces every entry but main's alone,
// which come from the newest record.
func TestUnitFetchMainOnlyTakesTheNewestRecordsMainOnlyEntries(t *testing.T) {
	bin := coverBinary(t)
	chain := []string{commitN(3), commitN(2), commitN(1)}
	h := &hub{published: map[string][]byte{
		commitN(2): zipped(t, recorded(t, bin, commitN(2), map[string][]string{awsJourneys: {"a"}, policy: {"b"}})),
		commitN(1): zipped(t, recorded(t, bin, commitN(1), map[string][]string{hostedVCS: {"a"}})),
	}}
	out := filepath.Join(t.TempDir(), "out")
	from, err := baseline.FetchMainOnly(t.Context(), h.gh, chain, mainTree, out)
	if err != nil || from != commitN(2) {
		t.Fatalf("FetchMainOnly = %q, %v; want the record of %s", from, err, commitN(2))
	}
	holds(t, out, map[string]string{awsJourneys: commitN(2)})
	if err := baseline.Check(out, commitN(3)); err != nil {
		t.Error(err)
	}

	// Without a record, or with one of another schema, nothing is known.
	for name, published := range map[string]map[string][]byte{
		"no record":      nil,
		"another schema": {commitN(2): archive(t, map[string]string{baseline.File: `{"schema": 2}`})},
	} {
		out := filepath.Join(t.TempDir(), "out")
		from, err := baseline.FetchMainOnly(t.Context(), (&hub{published: published}).gh, chain, mainTree, out)
		if err != nil || from != "" {
			t.Errorf("%s: %q, %v", name, from, err)
		}
		holds(t, out, map[string]string{})
	}

	failing := func(context.Context, ...string) ([]byte, error) { return nil, errors.New("HTTP 502") }
	if _, err := baseline.FetchMainOnly(t.Context(), failing, chain, mainTree, filepath.Join(t.TempDir(), "out")); !errors.Is(err, baseline.ErrBaseline) {
		t.Errorf("a failing lookup: %v", err)
	}
	spoiled := &hub{published: map[string][]byte{commitN(3): []byte("zip")}}
	if _, err := baseline.FetchMainOnly(t.Context(), spoiled.gh, chain, mainTree, filepath.Join(t.TempDir(), "out")); !errors.Is(err, baseline.ErrBaseline) {
		t.Errorf("an unreadable record: %v", err)
	}
	full := t.TempDir()
	writeFile(t, filepath.Join(full, "x"), "")
	if _, err := baseline.FetchMainOnly(t.Context(), h.gh, chain, mainTree, full); !errors.Is(err, baseline.ErrBaseline) {
		t.Errorf("a full output directory: %v", err)
	}
}
