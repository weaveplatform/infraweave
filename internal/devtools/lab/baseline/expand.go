package baseline

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
)

// ExpandedProfile is the profile Expand writes below the cover directory,
// one of the */coverage.out files make cover merges.
const ExpandedProfile = "baseline/coverage.out"

// Layout is what Expand reads beyond the baseline.
type Layout struct {
	// Go and Commands run go tool covdata textfmt in Dir.
	Go       string
	Commands command.Runner
	Dir      string
	// Module is the module path the profiles name files by.
	Module string
	// Changed returns the paths, relative to the module root, that differ
	// between commit and the tree under test.
	Changed func(ctx context.Context, commit string) ([]string, error)
}

// Expand writes the baseline in dir as one text profile at
// cover/ExpandedProfile. An entry recorded at an older commit holds the
// blocks of each file changed since at the file's old line ranges, beside
// the blocks this tree's runs record; a feature the test selection skipped covers
// nothing in a changed package, so its blocks there are uncovered
// statements this tree no longer has, which would lower their package's
// coverage. Expand drops each entry's blocks of the files changed since
// its commit and keeps one copy of every other block, with the highest
// count any entry recorded.
func Expand(ctx context.Context, dir, cover string, l Layout) error {
	b, err := Load(dir)
	if err != nil {
		return err
	}
	if err := emptyDir(cover); err != nil {
		return err
	}
	type group struct{ profiles, covdata []string }
	groups := map[string]*group{}
	for name, e := range b.Entries {
		g := groups[e.Commit]
		if g == nil {
			g = &group{}
			groups[e.Commit] = g
		}
		from := filepath.Join(dir, EntriesDir, filepath.FromSlash(name))
		if e.Kind == KindProfile {
			g.profiles = append(g.profiles, filepath.Join(from, ProfileFile))
		} else {
			g.covdata = append(g.covdata, from)
		}
	}
	tmp, err := os.MkdirTemp("", "baseline-profile-")
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	p := &profile{blocks: map[string]int64{}}
	for _, commit := range slices.Sorted(maps.Keys(groups)) {
		g := groups[commit]
		stale, err := l.stale(ctx, commit)
		if err != nil {
			return err
		}
		files := slices.Sorted(slices.Values(g.profiles))
		text, err := l.textfmt(ctx, dir, slices.Sorted(slices.Values(g.covdata)), filepath.Join(tmp, commit))
		if err != nil {
			return err
		}
		if text != "" {
			files = append(files, text)
		}
		for _, f := range files {
			if err := p.add(f, stale); err != nil {
				return err
			}
		}
	}
	return p.write(filepath.Join(cover, filepath.FromSlash(ExpandedProfile)))
}

// stale are the files, as profiles name them, changed since commit.
func (l Layout) stale(ctx context.Context, commit string) (map[string]bool, error) {
	changed, err := l.Changed(ctx, commit)
	if err != nil {
		return nil, fmt.Errorf("%w: the files changed since %s: %w", ErrBaseline, commit, err)
	}
	stale := map[string]bool{}
	for _, path := range changed {
		stale[l.Module+"/"+path] = true
	}
	return stale, nil
}

// live returns the blocks that ran in the covdata entry name of the
// baseline in dir, recorded at commit, without those of the files changed
// since; tmp is a scratch directory.
func (l Layout) live(ctx context.Context, dir, name, commit, tmp string) (map[string]bool, error) {
	stale, err := l.stale(ctx, commit)
	if err != nil {
		return nil, err
	}
	text, err := l.textfmt(ctx, dir, []string{filepath.Join(dir, EntriesDir, filepath.FromSlash(name))}, tmp)
	if err != nil || text == "" {
		return map[string]bool{}, err
	}
	p := &profile{blocks: map[string]int64{}}
	if err := p.add(text, stale); err != nil {
		return nil, err
	}
	live := map[string]bool{}
	for block, count := range p.blocks {
		if count > 0 {
			live[block] = true
		}
	}
	return live, nil
}

// textfmt writes the text profile of one commit's covdata entries below
// tmp and returns its path, or empty when they hold no counters. Only the
// meta files their counters name join them: textfmt reports every block of
// a meta file it is given, so another commit's would bring that commit's
// blocks back.
func (l Layout) textfmt(ctx context.Context, dir string, entries []string, tmp string) (string, error) {
	meta := filepath.Join(tmp, MetaDir)
	if err := os.MkdirAll(meta, 0o750); err != nil {
		return "", fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	needed := map[string]bool{}
	for _, e := range entries {
		files, err := os.ReadDir(e)
		if err != nil {
			return "", fmt.Errorf("%w: %w", ErrBaseline, err)
		}
		for _, f := range files {
			if m := counterPattern.FindStringSubmatch(f.Name()); m != nil {
				needed[m[1]] = true
			}
		}
	}
	if len(needed) == 0 {
		return "", nil
	}
	for _, hash := range slices.Sorted(maps.Keys(needed)) {
		if err := copyFile(filepath.Join(dir, MetaDir, "covmeta."+hash), filepath.Join(meta, "covmeta."+hash)); err != nil {
			return "", err
		}
	}
	out := filepath.Join(tmp, ProfileFile)
	var stderr bytes.Buffer
	if err := command.Run(ctx, l.Commands, command.Spec{
		Path: l.Go, Args: []string{"tool", "covdata", "textfmt", "-i=" + strings.Join(append(entries, meta), ","), "-o=" + out},
		Dir: l.Dir, Env: append(os.Environ(), "GOWORK=off"), Stderr: &stderr, Bound: covdataBound,
	}); err != nil {
		return "", fmt.Errorf("%w: go tool covdata textfmt: %w: %s", ErrBaseline, err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// profile is a text profile's blocks, each with its highest count.
type profile struct {
	mode   string
	blocks map[string]int64
}

// add reads a text profile's blocks, skipping those of stale files.
func (p *profile) add(file string, stale map[string]bool) error {
	raw, err := os.ReadFile(file) //nolint:gosec // a profile of the caller's baseline
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	lines := bufio.NewScanner(bytes.NewReader(raw))
	lines.Buffer(nil, 1<<20)
	if !lines.Scan() {
		return fmt.Errorf("%w: %s is empty", ErrBaseline, file)
	}
	mode, ok := strings.CutPrefix(lines.Text(), "mode: ")
	switch {
	case !ok:
		return fmt.Errorf("%w: %s does not start with its mode", ErrBaseline, file)
	case p.mode == "":
		p.mode = mode
	case p.mode != mode:
		return fmt.Errorf("%w: %s is of mode %s and an earlier profile of mode %s", ErrBaseline, file, mode, p.mode)
	}
	for lines.Scan() {
		line := lines.Text()
		space := strings.LastIndexByte(line, ' ')
		colon := strings.LastIndexByte(line, ':')
		if space < 0 || colon < 0 || colon > space {
			return fmt.Errorf("%w: %s: the line %q is no block", ErrBaseline, file, line)
		}
		count, err := strconv.ParseInt(line[space+1:], 10, 64)
		if err != nil {
			return fmt.Errorf("%w: %s: the line %q is no block", ErrBaseline, file, line)
		}
		if stale[line[:colon]] {
			continue
		}
		key := line[:space]
		p.blocks[key] = max(p.blocks[key], count)
	}
	if err := lines.Err(); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrBaseline, file, err)
	}
	return nil
}

// write writes the profile to file, its blocks sorted.
func (p *profile) write(file string) error {
	if p.mode == "" {
		return nil
	}
	var b strings.Builder
	b.WriteString("mode: " + p.mode + "\n")
	for _, key := range slices.Sorted(maps.Keys(p.blocks)) {
		b.WriteString(key + " " + strconv.FormatInt(p.blocks[key], 10) + "\n")
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		return fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	if err := os.WriteFile(file, []byte(b.String()), 0o600); err != nil { //nolint:gosec // below the caller's cover directory
		return fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	return nil
}
