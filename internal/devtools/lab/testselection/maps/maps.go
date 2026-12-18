package maps

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Schema is the map format this reader decodes. A map of another schema
// counts as missing, so the test selection runs everything rather than guess.
const Schema = 4

// ReadsFile is the one file of a map directory and of the selection-maps
// artifact.
const ReadsFile = "reads.json"

// ErrMaps is returned for a read map that is missing, of another schema or
// fails to decode, and for an artifact that holds another file.
var ErrMaps = errors.New("selection maps")

// Reads is reads.json: what each package's tests read from the repository
// on the recorded run.
type Reads struct {
	Schema int    `json:"schema"`
	Commit string `json:"commit"`
	// Reads maps a package directory, relative to the repository and
	// slash-separated, to what its tests read outside it.
	Reads map[string]Read `json:"reads"`
}

// Read is what one package's tests read: files, and directories they
// walked, so a file added under one later selects the package too. The
// directory RootListing stands for the names directly at the repository
// root, not for the tree below it. Files and Dirs are the union of
// Sources, which the test selection reads; Sources keep each recording job's part
// apart, so a job whose tests replayed from Go's cache, or did not run,
// keeps what it last recorded while another job of the same package
// records anew.
type Read struct {
	Files []string `json:"files"`
	Dirs  []string `json:"dirs"`
	// Sources maps a recording job, such as unit-linux or a capability
	// profile's ID, to what its test binaries read for the package.
	Sources map[string]Source `json:"sources"`
}

// Source is what one recording job's test binaries read for a package,
// in Read's form.
type Source struct {
	Files []string `json:"files"`
	Dirs  []string `json:"dirs"`
}

// Union is the Read of sources: their files, and their directories with
// one under another walked directory left out, as the outer one covers it;
// RootListing covers no directory. Both lists are sorted and never nil.
func Union(sources map[string]Source) Read {
	files, dirs := map[string]bool{}, map[string]bool{}
	for _, s := range sources {
		for _, f := range s.Files {
			files[f] = true
		}
		for _, d := range s.Dirs {
			dirs[d] = true
		}
	}
	walked := sortedKeys(dirs)
	outer := slices.DeleteFunc(slices.Clone(walked), func(d string) bool {
		return slices.ContainsFunc(walked, func(o string) bool { return o != d && o != RootListing && strings.HasPrefix(d, o+"/") })
	})
	if sources == nil {
		sources = map[string]Source{}
	}
	return Read{Files: sortedKeys(files), Dirs: outer, Sources: sources}
}

// Maps is the read map, recorded at Commit.
type Maps struct {
	Commit string
	Reads  map[string]Read
}

// RootListing is how reads.json names a listing of the repository root.
const RootListing = "."

var commitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

// Parse decodes reads.json.
func Parse(reads []byte) (*Maps, error) {
	r, err := ParseReads(reads)
	if err != nil {
		return nil, err
	}
	return &Maps{Commit: r.Commit, Reads: r.Reads}, nil
}

// ParseReads decodes and validates reads.json alone.
func ParseReads(raw []byte) (*Reads, error) {
	var r Reads
	if err := decode(ReadsFile, raw, &r); err != nil {
		return nil, err
	}
	if err := r.validate(); err != nil {
		return nil, err
	}
	return &r, nil
}

// Load reads and parses reads.json in dir.
func Load(dir string) (*Maps, error) {
	raw, err := os.ReadFile(filepath.Join(dir, ReadsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s is missing from %s", ErrMaps, ReadsFile, dir)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrMaps, err)
	}
	return Parse(raw)
}

// decode checks the schema before decoding strictly, so a map of a newer
// schema reports its schema rather than its first unknown key.
func decode(name string, raw []byte, out any) error {
	var probe struct {
		Schema int `json:"schema"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrMaps, name, err)
	}
	if probe.Schema != Schema {
		return fmt.Errorf("%w: %s has schema %d; this reader decodes %d", ErrMaps, name, probe.Schema, Schema)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrMaps, name, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: %s holds more than one JSON value", ErrMaps, name)
	}
	return nil
}

func (r *Reads) validate() error {
	if !commitPattern.MatchString(r.Commit) {
		return fmt.Errorf("%w: %s commit %q is not a full commit hash", ErrMaps, ReadsFile, r.Commit)
	}
	if r.Reads == nil {
		return fmt.Errorf("%w: %s has no reads", ErrMaps, ReadsFile)
	}
	for dir, read := range r.Reads {
		if !clean(dir) {
			return fmt.Errorf("%w: %s path %q is not clean and relative", ErrMaps, ReadsFile, dir)
		}
		for name, s := range read.Sources {
			if name == "" {
				return fmt.Errorf("%w: %s package %s has a source without a name", ErrMaps, ReadsFile, dir)
			}
			if err := validPaths(s.Files, s.Dirs); err != nil {
				return err
			}
		}
		// The test selection reads the union alone, so a union that lost a source's
		// path would select less than the sources say.
		want := Union(read.Sources)
		if !slices.Equal(read.Files, want.Files) || !slices.Equal(read.Dirs, want.Dirs) {
			return fmt.Errorf("%w: %s package %s reads files %v and directories %v, not the union of its sources, %v and %v",
				ErrMaps, ReadsFile, dir, read.Files, read.Dirs, want.Files, want.Dirs)
		}
	}
	return nil
}

func validPaths(files, dirs []string) error {
	for _, p := range files {
		if !clean(p) {
			return fmt.Errorf("%w: %s path %q is not clean and relative", ErrMaps, ReadsFile, p)
		}
	}
	for _, p := range dirs {
		if !clean(p) && p != RootListing {
			return fmt.Errorf("%w: %s directory %q is not clean and relative", ErrMaps, ReadsFile, p)
		}
	}
	return nil
}

// clean reports whether p is a clean, relative, slash-separated path that
// stays inside the repository.
func clean(p string) bool {
	return p != "" && p != "." && p != ".." && path.Clean(p) == p && !path.IsAbs(p) &&
		!strings.HasPrefix(p, "../") && !strings.Contains(p, "\\")
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
