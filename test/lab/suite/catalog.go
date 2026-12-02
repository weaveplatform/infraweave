package suite

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/weaveplatform/infraweave/test/lab/suites"
)

// PartitionsFile is the file of test/lab/suites that holds the partitions;
// every other *.yaml there is a suite.
const PartitionsFile = "partitions.yaml"

// ErrUnknownSuite is returned for a suite name no file defines.
var ErrUnknownSuite = errors.New("unknown suite")

// Catalog is every suite and the partitions they run.
type Catalog struct {
	suites     []Suite
	partitions Partitions
}

// Load returns the catalog of the suite files embedded from
// test/lab/suites, decoded once per process.
func Load() (*Catalog, error) { return embedded() }

var embedded = sync.OnceValues(func() (*Catalog, error) { return Parse(suites.Files) })

// Parse decodes and validates partitions.yaml and every other *.yaml at the
// root of fsys. A file of another extension is refused, so a misnamed suite
// cannot go unread.
func Parse(fsys fs.FS) (*Catalog, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("read suite files: %w", err)
	}
	c := &Catalog{}
	raw, err := fs.ReadFile(fsys, PartitionsFile)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidSuite, err)
	}
	if err := decodeStrict(raw, &c.partitions); err != nil {
		return nil, fmt.Errorf("%s: %w", PartitionsFile, err)
	}
	if err := c.partitions.validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", PartitionsFile, err)
	}
	names := c.partitions.Names()
	for _, e := range entries {
		if e.Name() == PartitionsFile {
			continue
		}
		name, ok := strings.CutSuffix(e.Name(), ".yaml")
		if e.IsDir() || !ok || path.Ext(name) != "" {
			return nil, fmt.Errorf("%w: %s is not a suite file, <suite>.yaml", ErrInvalidSuite, e.Name())
		}
		raw, err := fs.ReadFile(fsys, e.Name())
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", e.Name(), err)
		}
		s, err := parseSuite(name, raw, names)
		if err != nil {
			return nil, err
		}
		c.suites = append(c.suites, s)
	}
	return c, nil
}

// Suites are every suite, ordered by name.
func (c *Catalog) Suites() []Suite { return slices.Clone(c.suites) }

// Suite returns the suite called name.
func (c *Catalog) Suite(name string) (Suite, error) {
	i := slices.IndexFunc(c.suites, func(s Suite) bool { return s.Name == name })
	if i < 0 {
		return Suite{}, fmt.Errorf("%w %q", ErrUnknownSuite, name)
	}
	return c.suites[i], nil
}

// Partitions are the partitions of partitions.yaml.
func (c *Catalog) Partitions() *Partitions { return &c.partitions }
