package repofiles

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Schema is Map's format version.
const Schema = 3

// Map is what one recording directory's test binaries read, by package:
// infraweave-lab maps reads takes each recording job's Map as one source
// of the read map, reads.json.
type Map struct {
	Schema int `json:"schema"`
	// Commit is the 40-hex commit the recorded run tested.
	Commit string `json:"commit"`
	// Reads maps a package directory, relative to the module root and
	// slash-separated, to what its tests read outside it.
	Reads map[string]Paths `json:"reads"`
}

// Paths are what one package's tests read: files, and the directories
// they walked. Both are sorted and never null.
type Paths struct {
	Files []string `json:"files"`
	Dirs  []string `json:"dirs"`
}

// ErrRecording is returned for a recording directory Merge cannot turn
// into a map.
var ErrRecording = errors.New("repofiles: recording")

var commitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

// Merge reads every .jsonl recording in dir and returns the read map for
// commit. A directory under another one the same package walked is left
// out, as the outer one covers it; "." is the root's listing and covers
// no directory.
func Merge(dir, commit string) (*Map, error) {
	if !commitPattern.MatchString(commit) {
		return nil, fmt.Errorf("%w: commit %q is not a full commit hash", ErrRecording, commit)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRecording, err)
	}
	files := map[string]map[string]bool{}
	dirs := map[string]map[string]bool{}
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".jsonl" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name())) //nolint:forbidigo // this is the helper
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrRecording, err)
		}
		if err := decodeLines(e.Name(), raw, files, dirs); err != nil {
			return nil, err
		}
	}
	m := &Map{Schema: Schema, Commit: commit, Reads: map[string]Paths{}}
	for pkg := range packagesOf(files, dirs) {
		walked := sortedKeys(dirs[pkg])
		outer := slices.DeleteFunc(slices.Clone(walked), func(d string) bool {
			return slices.ContainsFunc(walked, func(o string) bool { return o != d && strings.HasPrefix(d, o+"/") })
		})
		m.Reads[pkg] = Paths{Files: sortedKeys(files[pkg]), Dirs: outer}
	}
	return m, nil
}

func decodeLines(name string, raw []byte, files, dirs map[string]map[string]bool) error {
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for n := 1; sc.Scan(); n++ {
		dec := json.NewDecoder(bytes.NewReader(sc.Bytes()))
		dec.DisallowUnknownFields()
		var r Record
		if err := dec.Decode(&r); err != nil {
			return fmt.Errorf("%w: %s:%d: %w", ErrRecording, name, n, err)
		}
		rootListing := r.Path == "." && r.Kind == KindDir
		if !clean(r.Package) || (!clean(r.Path) && !rootListing) {
			return fmt.Errorf("%w: %s:%d: package %q or path %q is not clean and relative", ErrRecording, name, n, r.Package, r.Path)
		}
		var into map[string]map[string]bool
		switch r.Kind {
		case KindFile:
			into = files
		case KindDir:
			into = dirs
		default:
			return fmt.Errorf("%w: %s:%d: kind %q is neither file nor dir", ErrRecording, name, n, r.Kind)
		}
		if into[r.Package] == nil {
			into[r.Package] = map[string]bool{}
		}
		into[r.Package][r.Path] = true
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrRecording, name, err)
	}
	return nil
}

func packagesOf(sets ...map[string]map[string]bool) map[string]bool {
	out := map[string]bool{}
	for _, set := range sets {
		for pkg := range set {
			out[pkg] = true
		}
	}
	return out
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// clean reports whether p is a clean, relative, slash-separated path
// inside the module other than its root; the read map's reader accepts
// no other, but for the root's listing.
func clean(p string) bool {
	return p != "" && p != "." && p != ".." && path.Clean(p) == p && !path.IsAbs(p) &&
		!strings.HasPrefix(p, "../") && !strings.Contains(p, `\`)
}
