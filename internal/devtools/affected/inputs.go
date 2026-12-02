package affected

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"gopkg.in/yaml.v3"
)

// MapFile is the input map's path, relative to the module root.
const MapFile = ".affected.yml"

// ErrMap is an input map that does not decode or names something that is
// not there.
var ErrMap = errors.New("affected: input map")

// Map is the input map: what the import graph cannot say about which
// tests read which files. Patterns are slash-separated, relative to the
// module root, and match as doublestar does: * within one path segment,
// ** across any number of them. Packages are named by directory.
type Map struct {
	// Documentation matches the paths no test reads. A changed path that
	// is in no package and that no input names runs everything unless it
	// matches here.
	Documentation []string `yaml:"documentation"`
	// TreeReaders are the packages whose tests walk the repository at
	// large, which every change selects.
	TreeReaders []string `yaml:"treeReaders"`
	// Inputs name, for files outside a package's own directory, the
	// packages whose tests read them.
	Inputs []Input `yaml:"inputs"`
}

// Input is one set of paths and the packages whose tests read them.
type Input struct {
	Paths    []string `yaml:"paths"`
	Packages []string `yaml:"packages"`
}

// ReadMap reads and checks the input map at file.
func ReadMap(file string) (*Map, error) {
	data, err := os.ReadFile(file) //nolint:gosec // the path is the caller's own checkout
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrMap, err)
	}
	return ParseMap(data)
}

// ParseMap decodes an input map, refusing unknown keys, a pattern that is
// not a relative doublestar pattern, an input without paths or packages,
// and a package that is not a clean relative directory.
func ParseMap(data []byte) (*Map, error) {
	var m Map
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&m); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: %w", ErrMap, err)
	}
	if err := checkPatterns("documentation", m.Documentation); err != nil {
		return nil, err
	}
	if err := checkPackages("treeReaders", m.TreeReaders); err != nil {
		return nil, err
	}
	for i, in := range m.Inputs {
		at := fmt.Sprintf("inputs[%d]", i)
		if len(in.Paths) == 0 || len(in.Packages) == 0 {
			return nil, fmt.Errorf("%w: %s needs paths and packages", ErrMap, at)
		}
		if err := checkPatterns(at+".paths", in.Paths); err != nil {
			return nil, err
		}
		if err := checkPackages(at+".packages", in.Packages); err != nil {
			return nil, err
		}
	}
	return &m, nil
}

func checkPatterns(at string, patterns []string) error {
	for _, p := range patterns {
		if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, `\`) ||
			path.Clean(p) != p || p == ".." || strings.HasPrefix(p, "../") || !doublestar.ValidatePattern(p) {
			return fmt.Errorf("%w: %s: %q is not a clean pattern relative to the module root", ErrMap, at, p)
		}
	}
	return nil
}

func checkPackages(at string, dirs []string) error {
	for _, d := range dirs {
		if d == "" || strings.HasPrefix(d, "/") || strings.Contains(d, `\`) ||
			path.Clean(d) != d || d == ".." || strings.HasPrefix(d, "../") {
			return fmt.Errorf("%w: %s: %q is not a package directory relative to the module root", ErrMap, at, d)
		}
	}
	return nil
}

// matches reports whether any of the patterns matches file. ParseMap has
// validated them, so a match cannot fail.
func matches(patterns []string, file string) bool {
	for _, p := range patterns {
		if ok, _ := doublestar.Match(p, file); ok {
			return true
		}
	}
	return false
}
