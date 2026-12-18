package changed

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/graph"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/maps"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// catalogueDir holds the capability profile files, relative to the
// repository.
const catalogueDir = "test/lab/hosting-environments"

// The rules a derived input comes from, as a decision names them.
const (
	RuleFiles          = "rule 1: its capability profile files"
	RuleRoots          = "rule 2: a Terraform root it applies or a local module that root names"
	RuleFeatures       = "rule 3: a feature file it runs"
	RuleTestBinary     = "rule 4a: a package its test binary links"
	RuleInfrastructure = "rule 4b: a package its provisioned test infrastructure's package links"
	RuleShipped        = "rule 4c: a package a shipped binary under cmd links"
	RuleImages         = "rule 4d: a package the binary the server and worker images copy links"
	RuleModules        = "rule 4: go.mod or go.sum, which pin what its packages link"
	RuleReads          = "rule 5: a path its test binary read on main"
)

// ErrDerive is returned for inputs a capability profile's derivation
// cannot establish: a missing package, an unreadable root or a module
// source that is not a literal.
var ErrDerive = errors.New("derive the inputs")

// Derived are the inputs of a scheduled run of one capability profile, as
// the catalogue, the import graph and main's recorded reads give them. A
// run is due when a path changed since its last pass is one of them.
//
// Rules 4a, 4c and 4d are wide: the features' test binary links every
// step package, and any change to a package a shipped binary, the server
// or a worker links counts. They over-select a scheduled run and cannot
// miss one, so "if changed" means that nothing that ships and nothing
// that tests it changed.
type Derived struct {
	// Paths are files, and directories ending in /, relative to the
	// repository (rules 1 to 3).
	Paths []string
	// Packages are the import paths of the packages whose sources count
	// (rule 4); go.mod and go.sum, which pin their dependencies, count with
	// them.
	Packages []string
	// TestBinaries are the import paths of the packages whose test binary
	// the run is: every file of theirs counts, tests and testdata
	// included.
	TestBinaries []string
	// Reads are what main's recorded run of the test binaries read (rule
	// 5).
	Reads selection.Read
	// rules are the rules each path, package and read came from.
	rules map[string][]string
}

// Rules are the rules input, a path, an import path or a read, came from.
func (d Derived) Rules(input string) []string { return d.rules[input] }

func (d *Derived) add(list *[]string, input, rule string) {
	if !slices.Contains(*list, input) {
		*list = append(*list, input)
	}
	if !slices.Contains(d.rules[input], rule) {
		d.rules[input] = append(d.rules[input], rule)
	}
}

// Inputs derives the inputs of capability profile s of catalogue c from
// the import graph g, the checkout's feature files and tree fsys, and
// main's recorded reads.
func Inputs(c *capabilityprofile.Catalog, g *graph.Graph, features *testselection.Features, fsys fs.FS, s capabilityprofile.Definition, reads *selection.Maps) (Derived, error) {
	d := Derived{rules: map[string][]string{}}
	gherkin := s.Runs == capabilityprofile.RunsGherkinFeatures
	d.add(&d.Paths, path.Join(catalogueDir, s.HostingEnvironment, s.Name+".yaml"), RuleFiles)
	if _, err := c.Environment(s.HostingEnvironment); err == nil {
		d.add(&d.Paths, path.Join(catalogueDir, s.HostingEnvironment, capabilityprofile.EnvironmentFile), RuleFiles)
	}
	if gherkin {
		d.add(&d.Paths, path.Join(catalogueDir, capabilityprofile.PlacementFile), RuleFiles)
	}
	for _, root := range s.TerraformRoots {
		dirs, err := moduleDirs(fsys, root)
		if err != nil {
			return d, err
		}
		for _, dir := range append([]string{root}, dirs...) {
			d.add(&d.Paths, dir+"/", RuleRoots)
		}
	}
	if gherkin {
		files, err := features.RunBy(s)
		if err != nil {
			return d, fmt.Errorf("%w: %w", ErrDerive, err)
		}
		for _, f := range files {
			d.add(&d.Paths, f, RuleFeatures)
		}
	}
	if err := d.packages(g, s); err != nil {
		return d, err
	}
	if len(d.Packages) > 0 {
		d.add(&d.Paths, "go.mod", RuleModules)
		d.add(&d.Paths, "go.sum", RuleModules)
	}
	if reads != nil {
		for _, ip := range d.TestBinaries {
			r := reads.Reads[g.Package(ip).Dir]
			for _, f := range r.Files {
				d.add(&d.Reads.Files, f, RuleReads)
			}
			for _, dir := range r.Dirs {
				d.add(&d.Reads.Dirs, dir, RuleReads)
			}
		}
	}
	return d, nil
}

// packages adds rule 4: what s's test binaries link with their tests, what
// its provisioned test infrastructure's package and the packages below its
// directory link, what the shipped binaries link for a target that runs
// them as the harness's own processes, and what the images' binary links
// for a run against a deployment.
func (d *Derived) packages(g *graph.Graph, s capabilityprofile.Definition) error {
	link := func(from string, tests bool, rule string) {
		for _, ip := range slices.Sorted(maps.Keys(g.Links(from, tests, nil))) {
			d.add(&d.Packages, ip, rule)
		}
	}
	switch {
	case len(s.Packages) > 0:
		// A bootstrapped-cloud-resources profile runs the test binaries of
		// its own packages alone.
		for _, pkg := range s.Packages {
			p := g.InDir(strings.TrimPrefix(pkg.Path, "./"))
			if p == nil {
				return fmt.Errorf("%w: the import graph has no package in %s", ErrDerive, pkg.Path)
			}
			d.add(&d.TestBinaries, p.ImportPath, RuleTestBinary)
			link(p.ImportPath, true, RuleTestBinary)
		}
	case s.Runs == capabilityprofile.RunsGoPackages:
		for _, p := range g.Packages() {
			if p.Acc {
				d.add(&d.TestBinaries, p.ImportPath, RuleTestBinary)
				link(p.ImportPath, true, RuleTestBinary)
			}
		}
	default:
		acc := g.InDir(testselection.AcceptanceDir)
		if acc == nil {
			return fmt.Errorf("%w: the import graph has no package in %s", ErrDerive, testselection.AcceptanceDir)
		}
		d.add(&d.TestBinaries, acc.ImportPath, RuleTestBinary)
		link(acc.ImportPath, true, RuleTestBinary)
	}
	dir, err := testselection.InfrastructurePackageDir(s.ProvisionedTestInfrastructure)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrDerive, err)
	}
	// The infrastructure's own package registers what it runs, such as a
	// version control provider, from the packages below it, which the
	// infraweave-lab binary links beside it.
	found := false
	for _, p := range g.Packages() {
		if p.Dir == dir || strings.HasPrefix(p.Dir, dir+"/") {
			found = true
			link(p.ImportPath, false, RuleInfrastructure)
		}
	}
	if !found {
		return fmt.Errorf("%w: the import graph has no package in %s", ErrDerive, dir)
	}
	if s.Target == capabilityprofile.TargetProcess {
		for _, bin := range testselection.ShippedBinaries(g) {
			link(bin.ImportPath, false, RuleShipped)
		}
	}
	if s.Target == capabilityprofile.TargetDeployed || s.ProvisionedTestInfrastructure == capabilityprofile.InfrastructureManagedCloudPlatform {
		bin := g.InDir(testselection.ImageBinaryDir)
		if bin == nil {
			return fmt.Errorf("%w: the import graph has no package in %s", ErrDerive, testselection.ImageBinaryDir)
		}
		link(bin.ImportPath, false, RuleImages)
	}
	return nil
}

// moduleDirs returns the directories, relative to fsys's root, that root's
// *.tf files name as local modules, a module source starting ./ or ../,
// followed transitively, each once. A registry or remote source is not
// followed; a source that is not a string literal, or that leaves the
// repository, is an error naming its file.
func moduleDirs(fsys fs.FS, root string) ([]string, error) {
	var out []string
	queue := []string{root}
	for len(queue) > 0 {
		dir := queue[0]
		queue = queue[1:]
		entries, err := fs.ReadDir(fsys, dir)
		if err != nil {
			return nil, fmt.Errorf("%w: read the Terraform root %s: %w", ErrDerive, dir, err)
		}
		for _, e := range entries {
			if e.IsDir() || path.Ext(e.Name()) != ".tf" {
				continue
			}
			file := path.Join(dir, e.Name())
			sources, err := localSources(fsys, file)
			if err != nil {
				return nil, err
			}
			for _, src := range sources {
				next := path.Join(dir, src)
				if next == ".." || strings.HasPrefix(next, "../") {
					return nil, fmt.Errorf("%w: %s: module source %q leaves the repository", ErrDerive, file, src)
				}
				if next != root && !slices.Contains(out, next) {
					out = append(out, next)
					queue = append(queue, next)
				}
			}
		}
	}
	return out, nil
}

// localSources returns the local module sources of the Terraform file.
func localSources(fsys fs.FS, file string) ([]string, error) {
	raw, err := fs.ReadFile(fsys, file)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDerive, err)
	}
	f, diags := hclsyntax.ParseConfig(raw, file, hcl.InitialPos)
	if diags.HasErrors() {
		return nil, fmt.Errorf("%w: %w", ErrDerive, diags)
	}
	body, ok := f.Body.(*hclsyntax.Body)
	if !ok {
		return nil, fmt.Errorf("%w: %s is not native Terraform syntax", ErrDerive, file)
	}
	var out []string
	for _, b := range body.Blocks {
		attr, ok := b.Body.Attributes["source"]
		if b.Type != "module" || !ok {
			continue
		}
		v, diags := attr.Expr.Value(nil)
		if diags.HasErrors() || v.IsNull() || !v.IsKnown() || v.Type() != cty.String {
			return nil, fmt.Errorf("%w: %s: the source of module %v is not a string literal", ErrDerive, file, b.Labels)
		}
		if src := v.AsString(); strings.HasPrefix(src, "./") || strings.HasPrefix(src, "../") {
			out = append(out, src)
		}
	}
	return out, nil
}
