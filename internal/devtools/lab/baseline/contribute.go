package baseline

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/maps"
)

// Main is what Contribute reads of the checkout and of GitHub.
type Main struct {
	Layout
	// Tree is what the checked-out commit holds.
	Tree Tree
	// GH runs gh.
	GH selection.GH
	// Ancestry returns the checked-out commit and all its ancestors, each
	// commit before its parents.
	Ancestry func(ctx context.Context) ([]string, error)
}

// Contributed is what a baseline holds of main-only coverage.
type Contributed struct {
	// MainOnly are the main-only entries, each with the commit it was
	// recorded at.
	MainOnly map[string]string
	// Skipped names each contribution of another schema.
	Skipped []string
}

// recording is one main-only entry, in the baseline directory dir.
type recording struct{ dir, name string }

// recordings are the main-only entries of a baseline and of the
// contributions to it, by capability profile entry and commit.
type recordings map[string]map[string][]recording

func (r recordings) add(profile, commit string, e recording) {
	if r[profile] == nil {
		r[profile] = map[string][]recording{}
	}
	r[profile][commit] = append(r[profile][commit], e)
}

// Contribute writes the baseline in dir to out with the main-only entries
// that contributors' runs on main recorded at commits the checkout
// descends from. Of a capability profile's entries the newest commit's is
// the profile's entry and the older ones its parts, whichever run ended
// first; two runs' of one commit are one entry. A contribution is never
// rewritten and every reader joins them all, so runs and pushes that end
// together cannot lose each other's.
func Contribute(ctx context.Context, dir, out string, m Main) (*Contributed, error) {
	b, err := Load(dir)
	if err != nil {
		return nil, err
	}
	if err := emptyDir(out); err != nil {
		return nil, err
	}
	commits, err := m.Ancestry(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: the commits the checkout descends from: %w", ErrBaseline, err)
	}
	age := make(map[string]int, len(commits))
	for i, c := range commits {
		age[c] = i
	}
	tmp, err := os.MkdirTemp("", "baseline-contributions-")
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	joined := &Baseline{Schema: Schema, Commit: b.Commit, Entries: map[string]Entry{}}
	held := recordings{}
	for _, name := range slices.Sorted(maps.Keys(b.Entries)) {
		profile, _ := profileOf(name)
		if m.Tree.mainOnly(name) {
			held.add(profile, b.Entries[name].Commit, recording{dir, name})
			continue
		}
		if err := copyEntry(dir, out, name, name); err != nil {
			return nil, err
		}
		joined.Entries[name] = b.Entries[name]
	}
	r := &Contributed{MainOnly: map[string]string{}}
	if r.Skipped, err = m.contributions(ctx, tmp, age, held); err != nil {
		return nil, err
	}
	for _, profile := range slices.Sorted(maps.Keys(held)) {
		if err := m.join(ctx, joined, out, tmp, profile, held[profile], age); err != nil {
			return nil, err
		}
	}
	if err := pruneMeta(out); err != nil {
		return nil, err
	}
	for name, e := range joined.Entries {
		if m.Tree.mainOnly(name) {
			r.MainOnly[name] = e.Commit
		}
	}
	return r, joined.write(out)
}

// contributions downloads every contribution of a commit in age below tmp,
// adds its main-only entries of those commits to held and returns the
// contributions of another schema. An entry a pull request's run produces
// is left out: the baseline has its own.
func (m Main) contributions(ctx context.Context, tmp string, age map[string]int, held recordings) ([]string, error) {
	in := func(commit string) bool { _, ok := age[commit]; return ok }
	found, err := selection.Contributions(ctx, m.GH, in)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	var skipped []string
	for _, c := range found {
		what := fmt.Sprintf("the coverage run %d recorded at %s", c.Run, c.Commit)
		dir := filepath.Join(tmp, strconv.FormatInt(c.ID, 10))
		b, err := download(ctx, m.GH, c.ID, dir)
		if errors.Is(err, ErrSchema) {
			skipped = append(skipped, what)
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		for name, e := range b.Entries {
			if profile, _ := profileOf(name); m.Tree.mainOnly(name) && in(e.Commit) {
				held.add(profile, e.Commit, recording{dir, name})
			}
		}
	}
	return skipped, nil
}

// join writes profile's recordings to out as its entry and parts, and
// drops the parts the others cover. A commit age lacks counts as older
// than every other.
func (m Main) join(ctx context.Context, joined *Baseline, out, tmp, profile string, byCommit map[string][]recording, age map[string]int) error {
	commits := slices.SortedFunc(maps.Keys(byCommit), func(a, b string) int {
		older := func(c string) int {
			if i, ok := age[c]; ok {
				return i
			}
			return len(age)
		}
		return older(a) - older(b)
	})
	var parts []string
	for i, commit := range commits {
		as := profile
		if i > 0 {
			as = profile + PartSeparator + commit
			parts = append(parts, as)
		}
		if err := m.combine(ctx, byCommit[commit], commit, out, as, tmp); err != nil {
			return err
		}
		joined.Entries[as] = Entry{Kind: KindCovdata, Commit: commit}
	}
	_, err := m.supersede(ctx, out, joined, profile, parts)
	return err
}

// combine writes one commit's recordings to out as the entry as. One that
// covers nothing the earlier ones lack is left out, so a contribution the
// baseline already holds changes nothing.
func (m Main) combine(ctx context.Context, all []recording, commit, out, as, tmp string) error {
	distinct := all[:1]
	if len(all) > 1 {
		covered := map[string]bool{}
		distinct = nil
		for _, e := range all {
			scratch, err := os.MkdirTemp(tmp, "live-")
			if err != nil {
				return fmt.Errorf("%w: %w", ErrBaseline, err)
			}
			live, err := m.live(ctx, e.dir, e.name, commit, scratch)
			if err != nil {
				return err
			}
			before := len(covered)
			maps.Copy(covered, live)
			if len(distinct) == 0 || len(covered) > before {
				distinct = append(distinct, e)
			}
		}
	}
	if len(distinct) == 1 {
		return copyEntry(distinct[0].dir, out, distinct[0].name, as)
	}
	var dirs []string
	for _, e := range distinct {
		dirs = append(dirs, filepath.Join(e.dir, EntriesDir, filepath.FromSlash(e.name)))
		if meta := filepath.Join(e.dir, MetaDir); !slices.Contains(dirs, meta) {
			dirs = append(dirs, meta)
		}
	}
	target := filepath.Join(out, EntriesDir, filepath.FromSlash(as))
	if err := os.MkdirAll(target, 0o750); err != nil {
		return fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	return m.compact(ctx, dirs, target, filepath.Join(out, MetaDir))
}

// FetchMainOnly writes to out the main-only entries of the newest record
// among chain, a first-parent chain newest first, as a baseline of
// chain's first commit, and returns the commit whose record it is. No
// record, or one of another schema, leaves a baseline without entries and
// returns no commit.
func FetchMainOnly(ctx context.Context, gh selection.GH, chain []string, tree Tree, out string) (string, error) {
	if err := emptyDir(out); err != nil {
		return "", err
	}
	only := &Baseline{Schema: Schema, Commit: chain[0], Entries: map[string]Entry{}}
	var rec *selection.Record
	var err error
	for i := 0; i < len(chain) && rec == nil; i++ {
		if rec, err = selection.Recorded(ctx, gh, chain[i], i < selection.LandedDepth); err != nil {
			return "", fmt.Errorf("%w: %w", ErrBaseline, err)
		}
	}
	if rec == nil {
		return "", only.write(out)
	}
	dir, err := os.MkdirTemp("", "main-only-baseline-")
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	b, err := download(ctx, gh, rec.Baseline.ID, dir)
	if errors.Is(err, ErrSchema) {
		return "", only.write(out)
	}
	if err != nil {
		return "", fmt.Errorf("the baseline of %s: %w", rec.Commit, err)
	}
	for name, e := range b.Entries {
		if !tree.mainOnly(name) {
			continue
		}
		if err := copyEntry(dir, out, name, name); err != nil {
			return "", err
		}
		only.Entries[name] = e
	}
	return rec.Commit, only.write(out)
}
