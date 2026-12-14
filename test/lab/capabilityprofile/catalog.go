package capabilityprofile

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"

	hostingenvironments "github.com/weaveplatform/infraweave/test/lab/hosting-environments"
)

// PlacementFile is the one file at the root of
// test/lab/hosting-environments; every capability profile file lies in a
// hosting environment's directory.
const PlacementFile = "gherkin-placement.yaml"

// ErrUnknownDefinition is returned for a capability profile no file
// defines.
var ErrUnknownDefinition = errors.New("unknown capability profile")

// Catalog is every capability profile definition, the hosting
// environments' environment.yaml files and the placement of the gherkin
// feature scenarios they run.
type Catalog struct {
	definitions  []Definition
	environments []Environment
	placement    Placement
}

// Load returns the catalog of the capability profile files embedded from
// test/lab/hosting-environments, decoded once per process.
func Load() (*Catalog, error) { return embedded() }

var embedded = sync.OnceValues(func() (*Catalog, error) { return Parse(hostingenvironments.Files) })

// Parse decodes and validates gherkin-placement.yaml at the root of fsys and every
// <hosting-environment>/<name>.yaml below it, with each cloud hosting
// environment's environment.yaml. Any other root entry, a
// directory that is not one of HostingEnvironments, a nested directory and
// a file of another extension are refused, so a misplaced definition cannot
// go unread.
func Parse(fsys fs.FS) (*Catalog, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("read the capability profile files: %w", err)
	}
	c := &Catalog{}
	raw, err := fs.ReadFile(fsys, PlacementFile)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidDefinition, err)
	}
	if err := decodeStrict(raw, &c.placement); err != nil {
		return nil, fmt.Errorf("%s: %w", PlacementFile, err)
	}
	if err := c.placement.validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", PlacementFile, err)
	}
	for _, e := range entries {
		switch {
		case e.Name() == PlacementFile && !e.IsDir():
			continue
		case !e.IsDir() || !slices.Contains(HostingEnvironments, e.Name()):
			return nil, fmt.Errorf("%w: %s is neither %s nor a hosting environment's directory, one of %v",
				ErrInvalidDefinition, e.Name(), PlacementFile, HostingEnvironments)
		}
		definitions, err := c.parseHostingEnvironment(fsys, e.Name())
		if err != nil {
			return nil, err
		}
		c.definitions = append(c.definitions, definitions...)
	}
	slices.SortFunc(c.definitions, func(a, b Definition) int { return strings.Compare(a.ID(), b.ID()) })
	return c, nil
}

// parseHostingEnvironment decodes every <name>.yaml of the directory dir
// and, beside them, its environment.yaml, which gives each managed cloud
// platform profile its roots, worker pool clouds and bounds.
func (c *Catalog) parseHostingEnvironment(fsys fs.FS, dir string) ([]Definition, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", dir, err)
	}
	var out []Definition
	raws := map[string][]byte{}
	var envRaw []byte
	for _, e := range entries {
		file := path.Join(dir, e.Name())
		name, ok := strings.CutSuffix(e.Name(), ".yaml")
		if e.IsDir() || !ok || path.Ext(name) != "" {
			return nil, fmt.Errorf("%w: %s is not a capability profile file, <hosting-environment>/<capability-profile>.yaml, nor %s",
				ErrInvalidDefinition, file, EnvironmentFile)
		}
		raw, err := fs.ReadFile(fsys, file)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", file, err)
		}
		if e.Name() == EnvironmentFile {
			envRaw = raw
			continue
		}
		d, err := parseDefinition(dir, name, raw, &c.placement)
		if err != nil {
			return nil, err
		}
		raws[name] = raw
		out = append(out, d)
	}
	if envRaw != nil {
		env, err := parseEnvironment(dir, envRaw, out)
		if err != nil {
			return nil, err
		}
		c.environments = append(c.environments, env)
		if env.ManagedCloudPlatform != nil {
			env.fill(out, raws, envRaw)
			return out, nil
		}
	}
	for _, d := range out {
		if d.ProvisionedTestInfrastructure == InfrastructureManagedCloudPlatform {
			return nil, fmt.Errorf("%s: %w: provisionedTestInfrastructure %s runs on the managedCloudPlatform of %s, which describes none",
				d.ID(), ErrInvalidDefinition, InfrastructureManagedCloudPlatform, path.Join(dir, EnvironmentFile))
		}
	}
	return out, nil
}

// Definitions are every definition, ordered by ID.
func (c *Catalog) Definitions() []Definition { return slices.Clone(c.definitions) }

// Definition returns the capability profile name of hostingEnvironment.
func (c *Catalog) Definition(hostingEnvironment, name string) (Definition, error) {
	return c.ByID(hostingEnvironment + "/" + name)
}

// ByID returns the definition whose ID is id, <hosting-environment>/<name>.
func (c *Catalog) ByID(id string) (Definition, error) {
	i := slices.IndexFunc(c.definitions, func(d Definition) bool { return d.ID() == id })
	if i < 0 {
		return Definition{}, fmt.Errorf("%w %q", ErrUnknownDefinition, id)
	}
	return c.definitions[i], nil
}

// InHostingEnvironment are the definitions of hostingEnvironment, ordered
// by name.
func (c *Catalog) InHostingEnvironment(hostingEnvironment string) []Definition {
	var out []Definition
	for _, d := range c.definitions {
		if d.HostingEnvironment == hostingEnvironment {
			out = append(out, d)
		}
	}
	return out
}

// Placement is the placement of gherkin-placement.yaml.
func (c *Catalog) Placement() *Placement { return &c.placement }
