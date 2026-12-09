package plan

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan/graph"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan/repo"
)

// The measurement passes when the median share of features the plan selects
// on a product commit is at most MeasurePass percent and the median share
// at parallel-job-partition grain exceeds it by at least MeasureGain points.
//
// The product-feature-acceptance jobs cost 56.7 job-minutes and the FIPS
// shards 64.5 on one gate run, and each job spends about 2.5 minutes before
// its first test, so selection can remove about 35 job-minutes inside the
// jobs. A median at or below 50% removes at least half of that on the typical
// product change. A gain below 15 points over parallel-job-partition grain
// means the import graph and the placement tags, which need no recorded map,
// already give the same saving.
const (
	MeasurePass = 50.0
	MeasureGain = 15.0
)

// measureWalk is how many first-parent commits Measure looks through for
// the commits it asks for.
const measureWalk = 400

// ErrMeasure is returned when the plan cannot be established well enough to
// measure it: a measurement of a run-everything rule would say nothing about
// the maps.
var ErrMeasure = errors.New("measure")

// Measured is what the plan selects for one commit of main.
type Measured struct {
	Commit, Date, Subject string
	// ProductPaths are the commit's changed paths that are sources of a
	// product package; Missing are the changed paths under the product
	// directories that no longer exist and belong to no package, which
	// cannot be attributed.
	ProductPaths, Missing int
	// Features is how many features the plan selects for the product paths
	// alone, ParallelJobPartitions how many parallel job partitions hold one
	// of them, and ParallelJobPartitionGrain how many features those
	// parallel job partitions hold: what runs if selection stops at the
	// parallel job partition.
	Features, ParallelJobPartitions, ParallelJobPartitionGrain int
	// CapabilityProfiles is how many capability profiles the plan selects.
	CapabilityProfiles int
	// FIPS is whether the plan selects the FIPS shards.
	FIPS bool
	// Whole is the selection for the commit's whole diff: "N features", or
	// "everything (<rule>: <detail>)".
	Whole string
}

// Measurement is the plan replayed over product commits of main.
type Measurement struct {
	// Head is the commit whose first parents were replayed; Maps is the
	// commit the one set of maps was recorded at; Command is what produced
	// the table.
	Head, Maps, Command string
	// All are the totals a selection chooses from.
	AllFeatures, AllParallelJobPartitions, AllCapabilityProfiles int
	Commits                                                      []Measured
}

// Median returns the median share of AllFeatures that the plan selects at
// feature grain and at parallel-job-partition grain, in percent, over the
// product paths of Commits.
func (m *Measurement) Median() (featureGrain, parallelJobPartitionGrain float64) {
	return percentile(m.shares(false), 0.5), percentile(m.shares(true), 0.5)
}

// Pass is whether the medians meet MeasurePass and MeasureGain.
func (m *Measurement) Pass() bool {
	f, p := m.Median()
	return f <= MeasurePass && p-f >= MeasureGain
}

// shares are each commit's selected features as a percentage of AllFeatures.
func (m *Measurement) shares(parallelJobPartitionGrain bool) []float64 {
	out := make([]float64, 0, len(m.Commits))
	for _, c := range m.Commits {
		n := c.Features
		if parallelJobPartitionGrain {
			n = c.ParallelJobPartitionGrain
		}
		out = append(out, m.percent(n))
	}
	return out
}

func (m *Measurement) percent(n int) float64 {
	if m.AllFeatures == 0 {
		return 0
	}
	return 100 * float64(n) / float64(m.AllFeatures)
}

// percentile is the q-quantile of values by linear interpolation, 0 for
// none.
func percentile(values []float64, q float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := slices.Sorted(slices.Values(values))
	at := q * float64(len(sorted)-1)
	lo, hi := int(math.Floor(at)), int(math.Ceil(at))
	return sorted[lo] + (sorted[hi]-sorted[lo])*(at-float64(lo))
}

// Measure replays the first commits product commits of s.Head, or HEAD, on
// the import graph and the maps recorded for HEAD: for each it asks choose
// what its product paths select, and what its whole diff selects. The graph
// and features are the checked-out ones for every commit, so a path that has
// since left the graph counts in Missing.
func (pl Planner) Measure(ctx context.Context, s Settings, commits int) (*Measurement, error) {
	if commits < 1 {
		return nil, fmt.Errorf("%w: --commits is %d, not at least 1", ErrMeasure, commits)
	}
	if s.Head == "" {
		s.Head = "HEAD"
	}
	in, r, head, err := pl.load(ctx, s)
	if err != nil {
		return nil, err
	}
	if checkedOut, err := r.Resolve(ctx, "HEAD"); err != nil || head != checkedOut {
		return nil, fmt.Errorf("%w: --head %s is not the checked-out commit, whose packages go list reads", ErrMeasure, s.Head)
	}
	// The base only locates the maps to fetch; given maps, a base that does not
	// resolve changes nothing about the replay.
	if in.revision != nil && in.revision.Rule == RuleBase && s.Maps != "" {
		in.revision = nil
	}
	if in.revision == nil {
		pl.loadMaps(ctx, r, s, &in)
	}
	for _, rule := range []*Everything{in.revision, in.goList, in.featErr, in.mapsErr} {
		if rule != nil {
			return nil, fmt.Errorf("%w: rule %s: %s", ErrMeasure, rule.Rule, rule.Detail)
		}
	}
	placement := in.catalog.Placement()
	m := &Measurement{Head: head, Maps: in.maps.Commit, Command: fmt.Sprintf("infraweave-lab plan measure --commits %d", commits)}
	for _, f := range in.features {
		if len(f.pullRequestPartitions(placement)) > 0 {
			m.AllFeatures++
		}
	}
	m.AllParallelJobPartitions = len(placement.ParallelJobPartitions)
	all, err := choose(withChanged(in, []string{"go.mod"}, nil))
	if err != nil {
		return nil, err
	}
	m.AllCapabilityProfiles = len(all.CapabilityProfiles.Entries)

	ancestors, err := r.FirstParents(ctx, head, measureWalk)
	if err != nil {
		return nil, fmt.Errorf("plan: %w", err)
	}
	for _, c := range ancestors {
		if len(m.Commits) == commits {
			break
		}
		// The root commit has no parent to diff from.
		change, err := r.Changed(ctx, c+"^", c)
		if err != nil {
			continue
		}
		var product []string
		missing := 0
		for _, p := range change.Paths {
			switch isProduct, isMissing := productPath(in.graph, r.Root, p); {
			case isProduct:
				product = append(product, p)
			case isMissing:
				missing++
			}
		}
		if len(product) == 0 {
			continue
		}
		measured, err := measureCommit(ctx, r, in, c, product, change)
		if err != nil {
			return nil, err
		}
		measured.Missing = missing
		m.Commits = append(m.Commits, measured)
	}
	return m, nil
}

// withChanged is in with another change.
func withChanged(in input, changed, root []string) input {
	in.changed, in.rootChanged = changed, root
	return in
}

func measureCommit(ctx context.Context, r *repo.Repo, in input, commit string, product []string, change *repo.Change) (Measured, error) {
	date, subject, err := r.Describe(ctx, commit)
	if err != nil {
		return Measured{}, fmt.Errorf("plan: %w", err)
	}
	m := Measured{Commit: commit, Date: date, Subject: subject, ProductPaths: len(product)}
	p, err := choose(withChanged(in, product, nil))
	if err != nil {
		return Measured{}, err
	}
	features, parallelJobPartitions := countFeatures(p)
	m.Features, m.ParallelJobPartitions = len(features), len(parallelJobPartitions)
	m.CapabilityProfiles, m.FIPS = len(p.CapabilityProfiles.Entries), p.FIPS.Selected
	for _, f := range in.features {
		if slices.ContainsFunc(f.pullRequestPartitions(in.catalog.Placement()), parallelJobPartitions.has) {
			m.ParallelJobPartitionGrain++
		}
	}
	whole, err := choose(withChanged(in, change.Paths, change.Root))
	if err != nil {
		return Measured{}, err
	}
	if e := whole.Everything; e != nil {
		m.Whole = fmt.Sprintf("everything (%s: %s)", e.Rule, e.Detail)
	} else {
		features, _ := countFeatures(whole)
		m.Whole = fmt.Sprintf("%d features", len(features))
	}
	return m, nil
}

type nameSet map[string]bool

func (s nameSet) has(name string) bool { return s[name] }

// countFeatures returns the distinct features p selects and the parallel job
// partitions that hold one.
func countFeatures(p *Plan) (features, parallelJobPartitions nameSet) {
	features, parallelJobPartitions = nameSet{}, nameSet{}
	for _, q := range p.Features.ParallelJobPartitions {
		parallelJobPartitions[q.Name] = true
		for _, e := range q.Entries {
			features[e.Name] = true
		}
	}
	return features, parallelJobPartitions
}

// productPath reports whether file is a source of a product package: one in
// api, or under cmd, pkg or internal outside internal/devtools. missing is
// set for a path under those directories that is gone from the checkout and
// belongs to no package, so it cannot be attributed.
func productPath(g *graph.Graph, root, file string) (product, missing bool) {
	pkg, source := g.Owner(file)
	if pkg != nil {
		return source && inProduct(pkg.Dir, true), false
	}
	if !inProduct(path.Dir(file), false) {
		return false, false
	}
	_, err := os.Stat(filepath.Join(root, filepath.FromSlash(file)))
	return false, errors.Is(err, os.ErrNotExist)
}

// inProduct reports whether dir holds product code. api counts only as a
// package directory, since its files below are other packages'.
func inProduct(dir string, exactAPI bool) bool {
	if dir == "api" || (!exactAPI && under(dir, "api")) {
		return true
	}
	if under(dir, "internal/devtools") {
		return false
	}
	return under(dir, "cmd") || under(dir, "pkg") || under(dir, "internal")
}

// WriteMarkdown writes the measurement as the document
// docs/implementation/selection-measurement.md.
func (m *Measurement) WriteMarkdown(w io.Writer) error {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	line("# Selection measurement")
	line("")
	line("Head: `%s`", m.Head)
	line("Maps recorded at: `%s`", m.Maps)
	line("Command: `%s`", m.Command)
	line("")
	line("Each row replays one product commit of the first-parent history of `Head`")
	line("against the import graph and the one set of maps above, not the commit's own")
	line("tree. A product commit changes a source of a package in `api`, or under `cmd`,")
	line("`pkg` or `internal` outside `internal/devtools`. The table's counts are of")
	line("the commit's product paths alone; `whole diff` is the selection for every path")
	line("the commit changed. The maps are the `selection-maps-<commit>` artifact of the")
	line("commit above, kept 90 days, so the table reproduces exactly only while it")
	line("exists. There are %d features with a pull request parallel job partition, %d", m.AllFeatures, m.AllParallelJobPartitions)
	line("parallel job partitions and %d capability profiles to select from.", m.AllCapabilityProfiles)
	line("")
	line(
		"| commit | date | subject | product paths | features selected / all (%%) | parallel job partitions / all | features at parallel-job-partition grain (%%) | capability profiles / all | FIPS | whole diff |",
	)
	line("|---|---|---|---|---|---|---|---|---|---|")
	missing := 0
	for _, c := range m.Commits {
		missing += c.Missing
		fips := "no"
		if c.FIPS {
			fips = "yes"
		}
		line("| %s | %s | %s | %d | %d / %d (%.1f%%) | %d / %d | %d (%.1f%%) | %d / %d | %s | %s |",
			field(c.Commit[:min(8, len(c.Commit))]), field(c.Date), field(c.Subject), c.ProductPaths,
			c.Features, m.AllFeatures, m.percent(c.Features),
			c.ParallelJobPartitions, m.AllParallelJobPartitions,
			c.ParallelJobPartitionGrain, m.percent(c.ParallelJobPartitionGrain),
			c.CapabilityProfiles, m.AllCapabilityProfiles, fips, field(c.Whole))
	}
	line("")
	line("## Summary")
	line("")
	line("Share of all features selected, in percent, over %d commits:", len(m.Commits))
	line("")
	line("| grain | median | lower quartile | upper quartile | maximum |")
	line("|---|---|---|---|---|")
	for _, g := range []struct {
		name   string
		shares []float64
	}{{"feature", m.shares(false)}, {"parallel job partition", m.shares(true)}} {
		line("| %s | %.1f | %.1f | %.1f | %.1f |", g.name,
			percentile(g.shares, 0.5), percentile(g.shares, 0.25), percentile(g.shares, 0.75), percentile(g.shares, 1))
	}
	line("")
	var low, mid, high int
	for _, f := range m.shares(false) {
		switch {
		case f <= 25:
			low++
		case f <= 50:
			mid++
		default:
			high++
		}
	}
	line("Commits at feature grain: %d at or below 25%% of the features, %d at or below 50%% and above 25%%, %d above 50%%.", low, mid, high)
	line("Product paths that no longer exist and belong to no package: %d.", missing)
	line("")
	f, p := m.Median()
	line("Threshold: the result is PASS when the median at feature grain is at most %.0f%% and the median at", MeasurePass)
	line("parallel-job-partition grain is at least %.0f points above it. The product-feature-acceptance", MeasureGain)
	line("jobs cost 56.7 job-minutes and the nine FIPS shards 64.5 on run 47821509729; each job")
	line("spends about 2.5 minutes before its first test, so the time selection can remove inside")
	line("a job is about 35 job-minutes. Below a 50%% median the map removes at least half of that on")
	line("the typical product pull request. A gain under %.0f points over parallel-job-partition grain", MeasureGain)
	line("means the import graph and the placement tags, which need no recorded map, already give the")
	line("same saving.")
	line("")
	line("Medians: feature grain %.1f%%, parallel-job-partition grain %.1f%%, gain %.1f points.", f, p, p-f)
	line("")
	result := "FAIL"
	if m.Pass() {
		result = "PASS"
	}
	line("Result: %s", result)
	_, err := io.WriteString(w, b.String())
	if err != nil {
		return fmt.Errorf("write the measurement: %w", err)
	}
	return nil
}

// field escapes text for one field of a table row.
func field(s string) string {
	return strings.NewReplacer("|", `\|`, "\n", " ").Replace(s)
}
