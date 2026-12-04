package coverage

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

var errProfile = errors.New("coverage profile")

// block is one Go cover block. Counts are combined as a set of statements
// that ran, since hit frequency does not affect the gate.
type block struct {
	statements int
	hit        bool
}

type profile map[string]block

func (p profile) read(r io.Reader, excludes map[string]bool) error {
	lines := bufio.NewScanner(r)
	if !lines.Scan() || strings.TrimSpace(lines.Text()) != "mode: atomic" {
		return fmt.Errorf("%w: expected atomic coverage", errProfile)
	}
	for lines.Scan() {
		fields := strings.Fields(lines.Text())
		if len(fields) != 3 {
			return fmt.Errorf("%w: malformed block %q", errProfile, lines.Text())
		}
		loc := fields[0]
		file, _, ok := strings.Cut(loc, ":")
		if !ok {
			return fmt.Errorf("%w: missing location in %q", errProfile, loc)
		}
		if excludes[file] {
			continue
		}
		statements, err := strconv.Atoi(fields[1])
		hits, hitErr := strconv.ParseUint(fields[2], 10, 64)
		if err != nil || hitErr != nil || statements < 0 {
			return fmt.Errorf("%w: malformed counts in %q", errProfile, lines.Text())
		}
		old, present := p[loc]
		if present && old.statements != statements {
			return fmt.Errorf("%w: conflicting statement counts at %s", errProfile, loc)
		}
		p[loc] = block{statements: statements, hit: old.hit || hits > 0}
	}
	if err := lines.Err(); err != nil {
		return fmt.Errorf("read coverage blocks: %w", err)
	}
	return nil
}

func (p profile) readFile(file string, excludes map[string]bool) error {
	f, err := os.Open(file) //nolint:gosec // the coverage file for this run
	if err != nil {
		return fmt.Errorf("open coverage file: %w", err)
	}
	defer f.Close()
	if err := p.read(f, excludes); err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	return nil
}

func (p profile) writeFile(file string) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		return fmt.Errorf("create coverage output directory: %w", err)
	}
	f, err := os.Create(file) //nolint:gosec // the selected coverage output
	if err != nil {
		return fmt.Errorf("create coverage output: %w", err)
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	_, _ = fmt.Fprintln(w, "mode: atomic")
	for _, loc := range slices.Sorted(maps.Keys(p)) {
		b := p[loc]
		hit := 0
		if b.hit {
			hit = 1
		}
		_, _ = fmt.Fprintf(w, "%s %d %d\n", loc, b.statements, hit)
	}
	if err := w.Flush(); err != nil {
		return fmt.Errorf("write coverage output: %w", err)
	}
	return nil
}
