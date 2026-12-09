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
	"strings"
)

// Schema is the map format this reader decodes. A map of another schema
// counts as missing, so the plan runs everything rather than guess.
const Schema = 3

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
// root, not for the tree below it.
type Read struct {
	Files []string `json:"files"`
	Dirs  []string `json:"dirs"`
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
		for _, p := range append([]string{dir}, read.Files...) {
			if !clean(p) {
				return fmt.Errorf("%w: %s path %q is not clean and relative", ErrMaps, ReadsFile, p)
			}
		}
		for _, p := range read.Dirs {
			if !clean(p) && p != RootListing {
				return fmt.Errorf("%w: %s directory %q is not clean and relative", ErrMaps, ReadsFile, p)
			}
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
