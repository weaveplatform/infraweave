package perpackage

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

// ErrProfile is returned for a coverage profile that does not parse or
// whose mode differs from the profiles merged before it.
var ErrProfile = errors.New("coverage profile")

// maxLine bounds one line of a profile: a block's file name and position.
const maxLine = 1 << 20

// Profile is a Go coverage profile merged from several: each block once,
// with its counts summed, or for mode set, set when any profile set it.
type Profile struct {
	mode string
	// counts maps a block, "file:start,end statements", to its count.
	counts map[string]int64
}

// NewProfile returns an empty profile, which takes the mode of the first
// profile added.
func NewProfile() *Profile { return &Profile{counts: map[string]int64{}} }

// AddFile merges the profile in file.
func (p *Profile) AddFile(file string) error {
	f, err := os.Open(file) //nolint:gosec // a profile go test wrote
	if err != nil {
		return fmt.Errorf("%w: %w", ErrProfile, err)
	}
	defer func() { _ = f.Close() }()
	if err := p.Add(f); err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	return nil
}

// Add merges the profile r holds.
func (p *Profile) Add(r io.Reader) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), maxLine)
	first := true
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if first {
			first = false
			mode, ok := strings.CutPrefix(line, "mode: ")
			if !ok {
				return fmt.Errorf("%w: the first line is %q, not mode: <mode>", ErrProfile, line)
			}
			if p.mode != "" && p.mode != mode {
				return fmt.Errorf("%w: mode %s, after profiles of mode %s", ErrProfile, mode, p.mode)
			}
			p.mode = mode
			continue
		}
		block, n, err := parseBlock(line)
		if err != nil {
			return err
		}
		if p.mode == "set" {
			p.counts[block] = max(p.counts[block], min(n, 1))
		} else {
			p.counts[block] += n
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("%w: %w", ErrProfile, err)
	}
	if first {
		return fmt.Errorf("%w: empty, with no mode line", ErrProfile)
	}
	return nil
}

// parseBlock splits a profile line, "file:sl.sc,el.ec statements count",
// into its block and count.
func parseBlock(line string) (string, int64, error) {
	i := strings.LastIndexByte(line, ' ')
	if i < 0 || !strings.Contains(line[:i], ":") || !strings.Contains(line[:i], " ") {
		return "", 0, fmt.Errorf("%w: %q is no block line", ErrProfile, line)
	}
	n, err := strconv.ParseInt(line[i+1:], 10, 64)
	if err != nil || n < 0 {
		return "", 0, fmt.Errorf("%w: %q has no count", ErrProfile, line)
	}
	return line[:i], n, nil
}

// WriteTo writes the profile, its blocks sorted; a profile nothing was
// added to is of mode atomic, the mode every run here uses.
func (p *Profile) WriteTo(w io.Writer) (int64, error) {
	bw := bufio.NewWriter(w)
	mode := p.mode
	if mode == "" {
		mode = "atomic"
	}
	n, _ := fmt.Fprintf(bw, "mode: %s\n", mode)
	total := int64(n)
	for _, block := range slices.Sorted(maps.Keys(p.counts)) {
		n, _ = fmt.Fprintf(bw, "%s %d\n", block, p.counts[block])
		total += int64(n)
	}
	if err := bw.Flush(); err != nil {
		return total, fmt.Errorf("%w: %w", ErrProfile, err)
	}
	return total, nil
}

// WriteFile writes the profile to file, creating its directory.
func (p *Profile) WriteFile(file string) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		return fmt.Errorf("%w: %w", ErrProfile, err)
	}
	f, err := os.Create(file) //nolint:gosec // the profile the caller names
	if err != nil {
		return fmt.Errorf("%w: %w", ErrProfile, err)
	}
	_, werr := p.WriteTo(f)
	return errors.Join(werr, f.Close())
}
