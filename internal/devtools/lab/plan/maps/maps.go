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
const Schema = 2

// The files of a map directory and of the selection-maps artifact.
const (
	ReadsFile    = "reads.json"
	FeaturesFile = "features.json"
)

// ErrMaps is returned for maps that are missing, of another schema, fail
// to decode, or were recorded at different commits.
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

// Features is features.json: what each acceptance feature, and each
// capability profile whose provisioned test infrastructure cannot tell its features' coverage apart, exercised on
// the recorded run.
type Features struct {
	Schema int    `json:"schema"`
	Commit string `json:"commit"`
	// Features maps a feature file, relative to test/acceptance as a
	// capability profile's features are, to what it exercised.
	Features map[string]Feature `json:"features"`
	// CapabilityProfiles maps the ID of a capability profile that runs
	// against a deployment to what its whole run exercised: the deployment's servers are not the
	// harness's subprocesses, so their coverage has no feature.
	CapabilityProfiles map[string]CapabilityProfile `json:"capabilityProfiles,omitempty"`
}

// Feature is what one feature exercised.
type Feature struct {
	// Packages are the import paths the feature's runs covered.
	Packages []string `json:"packages"`
	// Steps are the import paths of the step-definition packages whose
	// steps the feature used.
	Steps []string `json:"steps"`
	// Commit is the commit whose run recorded the entry, the feature's
	// last pass; a map without one gives the feature the map's commit.
	Commit string `json:"commit"`
	// Paths are repository paths that select the feature beyond its
	// packages and steps: those a change touched before a confirmed
	// selection miss of the feature. A re-record keeps them.
	Paths []string `json:"paths,omitempty"`
}

// CapabilityProfile is what one capability profile's run exercised.
type CapabilityProfile struct {
	// Packages are the import paths the run covered, its servers' and its
	// test binary's.
	Packages []string `json:"packages"`
	// Commit is the commit whose run recorded the entry, the capability
	// profile's last pass; a map without one gives it the map's commit.
	Commit string `json:"commit"`
}

// Maps are both maps, recorded at Commit.
type Maps struct {
	Commit             string
	Reads              map[string]Read
	Features           map[string]Feature
	CapabilityProfiles map[string]CapabilityProfile
}

// RootListing is how reads.json names a listing of the repository root.
const RootListing = "."

var commitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

// capabilityProfileID is the form of a capability profile's ID,
// <hosting-environment>/<capability-profile>, as test/lab/capabilityprofile
// names it.
var capabilityProfileID = regexp.MustCompile(`^[a-z0-9-]+/[a-z0-9-]+$`)

// Parse decodes reads.json and features.json and holds them to one commit.
func Parse(reads, features []byte) (*Maps, error) {
	r, err := ParseReads(reads)
	if err != nil {
		return nil, err
	}
	f, err := ParseFeatures(features)
	if err != nil {
		return nil, err
	}
	if r.Commit != f.Commit {
		return nil, fmt.Errorf("%w: %s records commit %s and %s commit %s", ErrMaps, ReadsFile, r.Commit, FeaturesFile, f.Commit)
	}
	return &Maps{Commit: r.Commit, Reads: r.Reads, Features: f.Features, CapabilityProfiles: f.CapabilityProfiles}, nil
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

// ParseFeatures decodes and validates features.json alone, as a recorded
// run writes it before the partitions' maps are joined. A feature or capability
// profile without a commit takes the map's.
func ParseFeatures(raw []byte) (*Features, error) {
	var f Features
	if err := decode(FeaturesFile, raw, &f); err != nil {
		return nil, err
	}
	if err := f.validate(); err != nil {
		return nil, err
	}
	return &f, nil
}

// Load reads and parses the two maps in dir.
func Load(dir string) (*Maps, error) {
	read := func(name string) ([]byte, error) {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%w: %s is missing from %s", ErrMaps, name, dir)
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrMaps, err)
		}
		return raw, nil
	}
	reads, err := read(ReadsFile)
	if err != nil {
		return nil, err
	}
	features, err := read(FeaturesFile)
	if err != nil {
		return nil, err
	}
	return Parse(reads, features)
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

func (f *Features) validate() error {
	if !commitPattern.MatchString(f.Commit) {
		return fmt.Errorf("%w: %s commit %q is not a full commit hash", ErrMaps, FeaturesFile, f.Commit)
	}
	if f.Features == nil {
		return fmt.Errorf("%w: %s has no features", ErrMaps, FeaturesFile)
	}
	for name, feature := range f.Features {
		if !clean(name) || path.Ext(name) != ".feature" {
			return fmt.Errorf("%w: %s feature %q is not a clean relative .feature path", ErrMaps, FeaturesFile, name)
		}
		if feature.Commit == "" {
			feature.Commit = f.Commit
			f.Features[name] = feature
		}
		if !commitPattern.MatchString(feature.Commit) {
			return fmt.Errorf("%w: %s feature %s commit %q is not a full commit hash", ErrMaps, FeaturesFile, name, feature.Commit)
		}
		for _, p := range feature.Paths {
			if !clean(p) {
				return fmt.Errorf("%w: %s feature %s path %q is not clean and relative", ErrMaps, FeaturesFile, name, p)
			}
		}
	}
	for name, s := range f.CapabilityProfiles {
		if !capabilityProfileID.MatchString(name) {
			return fmt.Errorf("%w: %s capability profile %q is not a capability profile ID", ErrMaps, FeaturesFile, name)
		}
		if s.Commit == "" {
			s.Commit = f.Commit
			f.CapabilityProfiles[name] = s
		}
		if !commitPattern.MatchString(s.Commit) {
			return fmt.Errorf("%w: %s capability profile %s commit %q is not a full commit hash", ErrMaps, FeaturesFile, name, s.Commit)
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
