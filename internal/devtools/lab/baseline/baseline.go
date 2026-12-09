package baseline

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/featuremap"
)

// Schema is the version of File this package reads and writes.
const Schema = 2

// The layout of a baseline directory.
const (
	// File is the baseline's index, baseline.json.
	File = "baseline.json"
	// MetaDir holds one copy of every coverage meta-data file the covdata
	// entries' counters need: a meta file describes a whole binary, and
	// every feature that ran the binary would hold its own copy.
	MetaDir = "meta"
	// EntriesDir holds one directory per entry, at the entry's name.
	EntriesDir = "entries"
	// ProfileFile is a profile entry's text coverage profile.
	ProfileFile = "coverage.out"
)

// Kind is how an entry holds its coverage.
type Kind string

const (
	// KindProfile is a text profile from go test -coverprofile, which Go's
	// test cache replays for a package it skips.
	KindProfile Kind = "profile"
	// KindCovdata is the counters of a GOCOVERDIR, whose meta files are in
	// MetaDir.
	KindCovdata Kind = "covdata"
)

// The entries' names: one per unit system, one for the Go acceptance
// packages, one per feature file, relative to test/acceptance, one per
// capability profile, capability-profile/<hosting-environment>/<name>, and
// one per parallel job partition,
// capability-profile/<hosting-environment>/<capability-profile>/<partition>.
// A capability profile's or partition's entry holds what its test binary
// and the processes every feature shares covered, which a run of some of
// its features covers only in part; its earlier entries stay beside it as
// parts named <entry>@<commit> while they hold coverage the newer ones
// lack.
const (
	UnitPrefix              = "unit/"
	Native                  = "go-acceptance-packages"
	FeaturePrefix           = "feature/"
	CapabilityProfilePrefix = "capability-profile/"
	PartSeparator           = "@"
)

// The artifacts a pull request's run uploads, which the coverage job
// downloads each into a directory of its name. An artifact name may not
// hold "/", so each other name is "cover-" and a capability profile's or
// parallel job partition's ID with "-" for "/":
// cover-local-machine-policy-workflows. The IDs themselves hold "-", so
// Collect resolves a name by exact match against the tree's catalogue and
// never splits one.
const (
	unitArtifact   = "cover-unit-"
	coverArtifact  = "cover-"
	nativeArtifact = "cover-local-machine-go-acceptance-packages"
)

// artifactName is the cover artifact of the capability profile or
// parallel job partition id.
func artifactName(id string) string {
	return coverArtifact + strings.ReplaceAll(id, "/", "-")
}

// ErrBaseline is returned for a baseline or run coverage that cannot be
// read, merged or written.
var ErrBaseline = errors.New("coverage baseline")

// ErrNoBaseline is returned by Fetch when main published no baseline for the
// commit, as a documentation-only or release-only merge publishes none. It
// is not an ErrBaseline: a caller that skips the merge on it still fails on
// every other fetch error.
var ErrNoBaseline = errors.New("no recorded baseline")

// ExitNoBaseline is the exit status of infraweave-lab when baseline fetch
// returns ErrNoBaseline; a workflow tells it from the status 1 of a failure.
const ExitNoBaseline = 3

// covdataBound bounds each go tool covdata call.
const covdataBound = 10 * time.Minute

var (
	commitPattern  = regexp.MustCompile(`^[0-9a-f]{40}$`)
	counterPattern = regexp.MustCompile(`^covcounters\.([0-9a-f]+)\.[0-9]+\.[0-9]+$`)
	metaPattern    = regexp.MustCompile(`^covmeta\.([0-9a-f]+)$`)
)

// Entry is one unit system's, the Go acceptance packages', one feature's,
// one capability profile's or one parallel job partition's coverage.
type Entry struct {
	Kind Kind `json:"kind"`
	// Commit is the commit whose run produced the entry.
	Commit string `json:"commit"`
}

// Baseline is baseline.json: the entries a commit's coverage gate merged.
type Baseline struct {
	Schema  int              `json:"schema"`
	Commit  string           `json:"commit"`
	Entries map[string]Entry `json:"entries"`
}

// Load reads dir's baseline.json, refusing another schema, an unknown key,
// a commit that is no full hash and an entry whose name or kind it does
// not know.
func Load(dir string) (*Baseline, error) {
	raw, err := os.ReadFile(filepath.Join(dir, File)) //nolint:gosec // the caller's baseline directory
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var b Baseline
	if err := dec.Decode(&b); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrBaseline, File, err)
	}
	if b.Schema != Schema {
		return nil, fmt.Errorf("%w: %s is schema %d, not %d", ErrBaseline, File, b.Schema, Schema)
	}
	if !commitPattern.MatchString(b.Commit) {
		return nil, fmt.Errorf("%w: %s names commit %q", ErrBaseline, File, b.Commit)
	}
	for name, e := range b.Entries {
		if err := checkEntry(name, e); err != nil {
			return nil, err
		}
	}
	if b.Entries == nil {
		b.Entries = map[string]Entry{}
	}
	return &b, nil
}

func checkEntry(name string, e Entry) error {
	known := name == Native || slices.ContainsFunc([]string{UnitPrefix, FeaturePrefix, CapabilityProfilePrefix}, func(p string) bool {
		rest, ok := strings.CutPrefix(name, p)
		return ok && rest != ""
	})
	switch {
	case !known || !fs.ValidPath(name):
		return fmt.Errorf("%w: unknown entry %q", ErrBaseline, name)
	case e.Kind != KindProfile && e.Kind != KindCovdata:
		return fmt.Errorf("%w: entry %s has kind %q", ErrBaseline, name, e.Kind)
	case !commitPattern.MatchString(e.Commit):
		return fmt.Errorf("%w: entry %s names commit %q", ErrBaseline, name, e.Commit)
	}
	if _, commit, part := strings.Cut(name, PartSeparator); part && (!strings.HasPrefix(name, CapabilityProfilePrefix) || commit != e.Commit) {
		return fmt.Errorf("%w: entry %s is no part of a capability profile recorded at its commit %s", ErrBaseline, name, e.Commit)
	}
	return nil
}

// profileOf returns the capability profile or parallel job partition
// entry an entry or part of one belongs to.
func profileOf(name string) (string, bool) {
	if !strings.HasPrefix(name, CapabilityProfilePrefix) {
		return "", false
	}
	profile, _, _ := strings.Cut(name, PartSeparator)
	return profile, true
}

func (b *Baseline) write(dir string) error {
	raw, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	if err := os.WriteFile(filepath.Join(dir, File), append(raw, '\n'), 0o600); err != nil {
		return fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	return nil
}

// source is what one of a run's entries is made of: a profile file, or
// the GOCOVERDIRs whose counters merge into it.
type source struct {
	kind  Kind
	files []string
}

// Collect reads the coverage artifacts of a run downloaded into run, each
// in a directory of its name, into the entries they make, resolving each
// name against tree:
//
//   - cover-unit-<system>/coverage.out is entry unit/<system>;
//   - cover-local-machine-go-acceptance-packages/coverage.out is entry
//     go-acceptance-packages;
//   - each feature directory of a parallel job partition's artifact,
//     cover-local-machine-product-feature-acceptance-<partition>/by-feature,
//     is entry feature/<feature>, and the partition's test binary, at the
//     top of the artifact, with the processes its features share is entry
//     capability-profile/local-machine/product-feature-acceptance/<partition>;
//   - every GOCOVERDIR in a capability profile's artifact,
//     cover-<hosting-environment>-<capability-profile>, is entry
//     capability-profile/<hosting-environment>/<capability-profile>.
//
// A feature several partitions ran is one entry. Any other artifact, and
// a partition without per-feature coverage, is refused: its coverage
// would leave the gate unseen.
func Collect(run string, tree Tree) (map[string]source, error) {
	artifacts, err := os.ReadDir(run)
	if err != nil {
		return nil, fmt.Errorf("%w: the run's coverage: %w", ErrBaseline, err)
	}
	partitions, profiles := map[string]string{}, map[string]string{}
	for _, id := range tree.ParallelJobPartitions {
		partitions[artifactName(id)] = id
	}
	for _, id := range tree.CapabilityProfiles {
		profiles[artifactName(id)] = id
	}
	out := map[string]source{}
	for _, a := range artifacts {
		if !a.IsDir() {
			continue
		}
		dir := filepath.Join(run, a.Name())
		name := a.Name()
		switch {
		case strings.HasPrefix(name, unitArtifact) && name != unitArtifact:
			out[UnitPrefix+strings.TrimPrefix(name, unitArtifact)] = source{kind: KindProfile, files: []string{filepath.Join(dir, ProfileFile)}}
		case name == nativeArtifact:
			out[Native] = source{kind: KindProfile, files: []string{filepath.Join(dir, ProfileFile)}}
		case partitions[name] != "":
			if err := collectPartition(dir, partitions[name], out); err != nil {
				return nil, err
			}
		case profiles[name] != "":
			dirs, err := coverDirs(dir)
			if err != nil {
				return nil, err
			}
			out[CapabilityProfilePrefix+profiles[name]] = source{kind: KindCovdata, files: dirs}
		default:
			return nil, fmt.Errorf("%w: %s is no coverage artifact of the tree's capability profiles", ErrBaseline, name)
		}
	}
	for name, s := range out {
		if s.kind != KindProfile {
			continue
		}
		if _, err := os.Stat(s.files[0]); err != nil {
			return nil, fmt.Errorf("%w: entry %s: %w", ErrBaseline, name, err)
		}
	}
	return out, nil
}

func collectPartition(dir, partition string, out map[string]source) error {
	byFeature := filepath.Join(dir, featuremap.FeatureCoverDir)
	if _, err := os.Stat(byFeature); err != nil {
		return fmt.Errorf("%w: %s holds no per-feature coverage, which only a run with --record-features writes: %w",
			ErrBaseline, filepath.Base(dir), err)
	}
	features, err := featuremap.FeatureDirs(byFeature)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	for name, d := range features {
		own, err := coverDirs(d)
		if err != nil {
			return err
		}
		s := out[FeaturePrefix+name]
		s.kind = KindCovdata
		s.files = append(s.files, own...)
		out[FeaturePrefix+name] = s
	}
	own := source{kind: KindCovdata}
	if ok, err := holdsMeta(dir); err != nil || ok {
		if err != nil {
			return err
		}
		own.files = append(own.files, dir)
	}
	shared, err := coverDirs(filepath.Join(dir, featuremap.SharedCoverDir))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	own.files = append(own.files, shared...)
	out[CapabilityProfilePrefix+partition] = own
	return nil
}

// holdsMeta reports whether dir itself holds a coverage meta-data file.
func holdsMeta(dir string) (bool, error) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	return slices.ContainsFunc(files, func(f fs.DirEntry) bool { return metaPattern.MatchString(f.Name()) }), nil
}

// coverDirs are the directories at or below root that hold a coverage
// meta-data file.
func coverDirs(root string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && metaPattern.MatchString(d.Name()) && !slices.Contains(out, filepath.Dir(p)) {
			out = append(out, filepath.Dir(p))
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	return out, nil
}

// Tree is what the merged commit holds: the feature files, relative to
// test/acceptance, the capability profiles' IDs,
// <hosting-environment>/<name>, and the parallel job partitions' IDs,
// <hosting-environment>/<capability-profile>/<partition>. Collect resolves
// the run's artifacts against its IDs, and Merge keeps a base entry only
// while the tree still has its feature, capability profile or partition.
type Tree struct {
	Features              []string
	CapabilityProfiles    []string
	ParallelJobPartitions []string
}

func (t Tree) keeps(name string) bool {
	if profile, ok := profileOf(name); ok {
		id := strings.TrimPrefix(profile, CapabilityProfilePrefix)
		return slices.Contains(t.CapabilityProfiles, id) || slices.Contains(t.ParallelJobPartitions, id)
	}
	if feature, ok := strings.CutPrefix(name, FeaturePrefix); ok {
		return slices.Contains(t.Features, feature)
	}
	return true
}

// Options are one Merge.
type Options struct {
	// Layout runs go tool covdata and names the files changed since a
	// capability profile part's commit, whose blocks no longer count.
	Layout
	// Base is main's baseline directory, or empty for none.
	Base string
	// Run is the directory of the run's downloaded coverage artifacts.
	Run string
	// Commit is the commit the run tested, which the new baseline names.
	Commit string
	// Output is the directory the new baseline is written to; it must not
	// exist or be empty.
	Output string
	// Tree is what the run's commit holds.
	Tree Tree
}

// Report is what a Merge took from where: the entries the run produced,
// those kept from the base, those dropped with their feature, capability
// profile or parallel job partition, and the parts whose coverage newer
// parts hold.
type Report struct {
	Ran, Kept, Dropped, Superseded []string
}

// Merge writes the baseline of a run: each entry the run produced, its
// covdata compacted to one counter file per binary, and each entry of the
// base the run did not produce whose feature, capability profile or
// parallel job partition the tree still has; one the tree lost drops out.
func Merge(ctx context.Context, o Options) (*Report, error) {
	if !commitPattern.MatchString(o.Commit) {
		return nil, fmt.Errorf("%w: --commit %q is no full commit hash", ErrBaseline, o.Commit)
	}
	run, err := Collect(o.Run, o.Tree)
	if err != nil {
		return nil, err
	}
	base := &Baseline{Entries: map[string]Entry{}}
	if o.Base != "" {
		if base, err = Load(o.Base); err != nil {
			return nil, err
		}
	}
	if err := emptyDir(o.Output); err != nil {
		return nil, err
	}
	out := &Baseline{Schema: Schema, Commit: o.Commit, Entries: map[string]Entry{}}
	r := &Report{Ran: []string{}, Kept: []string{}, Dropped: []string{}, Superseded: []string{}}
	parts := map[string][]string{}
	for _, name := range slices.Sorted(maps.Keys(base.Entries)) {
		e := base.Entries[name]
		_, ran := run[name]
		profile, isProfile := profileOf(name)
		_, profileRan := run[profile]
		as := name
		switch {
		case !o.Tree.keeps(name):
			r.Dropped = append(r.Dropped, name)
			continue
		case ran && isProfile:
			as = name + PartSeparator + e.Commit
		case ran:
			continue
		}
		if err := copyEntry(o.Base, o.Output, name, as); err != nil {
			return nil, err
		}
		out.Entries[as] = e
		if isProfile && profileRan {
			parts[profile] = append(parts[profile], as)
		} else {
			r.Kept = append(r.Kept, as)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(run)) {
		s := run[name]
		target := filepath.Join(o.Output, EntriesDir, filepath.FromSlash(name))
		if err := os.MkdirAll(target, 0o750); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrBaseline, err)
		}
		if s.kind == KindProfile {
			err = copyFile(s.files[0], filepath.Join(target, ProfileFile))
		} else {
			err = o.compact(ctx, s.files, target, filepath.Join(o.Output, MetaDir))
		}
		if err != nil {
			return nil, fmt.Errorf("entry %s: %w", name, err)
		}
		out.Entries[name] = Entry{Kind: s.kind, Commit: o.Commit}
		r.Ran = append(r.Ran, name)
	}
	for _, profile := range slices.Sorted(maps.Keys(parts)) {
		superseded, err := o.supersede(ctx, out, profile, parts[profile])
		if err != nil {
			return nil, err
		}
		for _, part := range parts[profile] {
			if !slices.Contains(superseded, part) {
				r.Kept = append(r.Kept, part)
			}
		}
		r.Superseded = append(r.Superseded, superseded...)
	}
	slices.Sort(r.Kept)
	if err := pruneMeta(o.Output); err != nil {
		return nil, err
	}
	return r, out.write(o.Output)
}

// supersede removes from out the parts of profile whose live blocks
// profile's other entries cover: the blocks that ran, without those of the
// files changed since the part's commit. Each removal leaves the union of
// what profile's remaining entries cover unchanged, so the order is
// free.
func (o Options) supersede(ctx context.Context, out *Baseline, profile string, parts []string) ([]string, error) {
	tmp, err := os.MkdirTemp("", "baseline-parts-")
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	live := map[string]map[string]bool{}
	for i, name := range append([]string{profile}, parts...) {
		blocks, err := o.live(ctx, o.Output, name, out.Entries[name].Commit, filepath.Join(tmp, strconv.Itoa(i)))
		if err != nil {
			return nil, err
		}
		live[name] = blocks
	}
	var superseded []string
	for _, part := range parts {
		covered := func(block string) bool {
			for name, blocks := range live {
				if name != part && blocks[block] {
					return true
				}
			}
			return false
		}
		if !slices.ContainsFunc(slices.Collect(maps.Keys(live[part])), func(b string) bool { return !covered(b) }) {
			delete(live, part)
			delete(out.Entries, part)
			if err := os.RemoveAll(filepath.Join(o.Output, EntriesDir, filepath.FromSlash(part))); err != nil {
				return nil, fmt.Errorf("%w: %w", ErrBaseline, err)
			}
			superseded = append(superseded, part)
		}
	}
	return superseded, nil
}

// compact merges dirs' counters into one file per binary in target and
// moves their meta files into meta, keeping one copy of each.
func (o Options) compact(ctx context.Context, dirs []string, target, meta string) error {
	if len(dirs) == 0 {
		return nil
	}
	tmp, err := os.MkdirTemp("", "baseline-covdata-")
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	var stderr bytes.Buffer
	if err := command.Run(ctx, o.Commands, command.Spec{
		Path: o.Go, Args: []string{"tool", "covdata", "merge", "-i=" + strings.Join(dirs, ","), "-o=" + tmp},
		Dir: o.Dir, Env: append(os.Environ(), "GOWORK=off"), Stderr: &stderr, Bound: covdataBound,
	}); err != nil {
		return fmt.Errorf("%w: go tool covdata merge: %w: %s", ErrBaseline, err, strings.TrimSpace(stderr.String()))
	}
	if err := os.MkdirAll(meta, 0o750); err != nil {
		return fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	files, err := os.ReadDir(tmp)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	for _, f := range files {
		from := filepath.Join(tmp, f.Name())
		switch {
		case metaPattern.MatchString(f.Name()):
			if _, err := os.Stat(filepath.Join(meta, f.Name())); err == nil {
				continue
			}
			err = copyFile(from, filepath.Join(meta, f.Name()))
		case counterPattern.MatchString(f.Name()):
			err = copyFile(from, filepath.Join(target, f.Name()))
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// copyEntry copies the entry name of base to out as the entry as, with the
// meta files its counters name.
func copyEntry(base, out, name, as string) error {
	from := filepath.Join(base, EntriesDir, filepath.FromSlash(name))
	to := filepath.Join(out, EntriesDir, filepath.FromSlash(as))
	if err := os.MkdirAll(to, 0o750); err != nil {
		return fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	files, err := os.ReadDir(from)
	if err != nil {
		return fmt.Errorf("%w: entry %s: %w", ErrBaseline, name, err)
	}
	for _, f := range files {
		if err := copyFile(filepath.Join(from, f.Name()), filepath.Join(to, f.Name())); err != nil {
			return err
		}
		m := counterPattern.FindStringSubmatch(f.Name())
		if m == nil {
			continue
		}
		metaFile := "covmeta." + m[1]
		if _, err := os.Stat(filepath.Join(out, MetaDir, metaFile)); err == nil {
			continue
		}
		if err := os.MkdirAll(filepath.Join(out, MetaDir), 0o750); err != nil {
			return fmt.Errorf("%w: %w", ErrBaseline, err)
		}
		if err := copyFile(filepath.Join(base, MetaDir, metaFile), filepath.Join(out, MetaDir, metaFile)); err != nil {
			return fmt.Errorf("entry %s: %w", name, err)
		}
	}
	return nil
}

// counters are the meta hashes the counter files below dir name, each
// with the files naming it.
func counters(dir string) (map[string][]string, error) {
	out := map[string][]string{}
	err := filepath.WalkDir(filepath.Join(dir, EntriesDir), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if m := counterPattern.FindStringSubmatch(d.Name()); m != nil && !d.IsDir() {
			out[m[1]] = append(out[m[1]], p)
		}
		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	return out, nil
}

// pruneMeta removes the meta files no counter file names.
func pruneMeta(dir string) error {
	used, err := counters(dir)
	if err != nil {
		return err
	}
	files, err := os.ReadDir(filepath.Join(dir, MetaDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	for _, f := range files {
		m := metaPattern.FindStringSubmatch(f.Name())
		if m != nil && used[m[1]] != nil {
			continue
		}
		if err := os.Remove(filepath.Join(dir, MetaDir, f.Name())); err != nil {
			return fmt.Errorf("%w: %w", ErrBaseline, err)
		}
	}
	return nil
}

// Publish copies the baseline in dir to out as commit's: the baseline and
// every entry its own run produced name commit, and the entries it kept
// from older runs keep theirs.
func Publish(dir, out, commit string) error {
	if !commitPattern.MatchString(commit) {
		return fmt.Errorf("%w: --commit %q is no full commit hash", ErrBaseline, commit)
	}
	b, err := Load(dir)
	if err != nil {
		return err
	}
	if err := emptyDir(out); err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(b.Entries)) {
		if err := copyEntry(dir, out, name, name); err != nil {
			return err
		}
		if e := b.Entries[name]; e.Commit == b.Commit {
			e.Commit = commit
			b.Entries[name] = e
		}
	}
	b.Commit = commit
	return b.write(out)
}

// Check reads back the baseline in dir as a coverage gate reads it: its
// baseline.json loads and names commit, each profile entry holds its
// profile, and each covdata entry's counters have their meta files. A
// merge that fails partway leaves entries and meta files without
// baseline.json, and an upload of that directory publishes the newest
// coverage-baseline-<commit> artifact, which every plan reading commit
// then fetches and fails on.
func Check(dir, commit string) error {
	b, err := Load(dir)
	if err != nil {
		return err
	}
	if b.Commit != commit {
		return fmt.Errorf("%w: %s is the baseline of commit %s, not %s", ErrBaseline, dir, b.Commit, commit)
	}
	for _, name := range slices.Sorted(maps.Keys(b.Entries)) {
		entry := filepath.Join(dir, EntriesDir, filepath.FromSlash(name))
		if b.Entries[name].Kind == KindProfile {
			if _, err := os.Stat(filepath.Join(entry, ProfileFile)); err != nil {
				return fmt.Errorf("%w: entry %s: %w", ErrBaseline, name, err)
			}
			continue
		}
		files, err := os.ReadDir(entry)
		if err != nil {
			return fmt.Errorf("%w: entry %s: %w", ErrBaseline, name, err)
		}
		for _, f := range files {
			m := counterPattern.FindStringSubmatch(f.Name())
			if m == nil {
				continue
			}
			if _, err := os.Stat(filepath.Join(dir, MetaDir, "covmeta."+m[1])); err != nil {
				return fmt.Errorf("%w: entry %s: %w", ErrBaseline, name, err)
			}
		}
	}
	return nil
}

// emptyDir creates dir, or accepts it when it exists and is empty.
func emptyDir(dir string) error {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	if len(entries) > 0 {
		return fmt.Errorf("%w: %s is not empty", ErrBaseline, dir)
	}
	return nil
}

// copyFile copies a coverage file whole: a counter file is kilobytes, a
// meta file a few megabytes and a profile tens.
func copyFile(from, to string) error {
	raw, err := os.ReadFile(from) //nolint:gosec // the caller's coverage files
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	if err := os.WriteFile(to, raw, 0o600); err != nil { //nolint:gosec // below the caller's output or cover directory
		return fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	return nil
}
