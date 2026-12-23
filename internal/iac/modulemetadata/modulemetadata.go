package modulemetadata

import (
	"cmp"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclparse"
	"github.com/hashicorp/terraform-config-inspect/tfconfig"
)

// Metadata is what the server reads from a version's source: its root
// module, each directory under modules and each under examples.
//
// ref: report 15 § 6.6; decision 0014 § "Module versions" (Metadata)
type Metadata struct {
	Root       ModuleMetadata   `json:"root"`
	Submodules []ModuleMetadata `json:"submodules"`
	Examples   []ModuleMetadata `json:"examples"`
}

// ModuleMetadata is one directory of a version's source. Name is the
// directory's base name, the module's name for the root; Readme and
// Changelog are README.md and CHANGELOG.md, "" when absent; Empty is a
// directory with no .tf or .tf.json file. Dependencies lists none of the
// directory's module blocks, as Spacelift lists none, whatever their
// source.
type ModuleMetadata struct {
	Path                 string                     `json:"path"`
	Name                 string                     `json:"name"`
	Readme               string                     `json:"readme"`
	Changelog            string                     `json:"changelog"`
	Empty                bool                       `json:"empty"`
	Inputs               []ModuleInput              `json:"inputs"`
	Outputs              []ModuleOutput             `json:"outputs"`
	Dependencies         []string                   `json:"dependencies"`
	ProviderDependencies []ModuleProviderDependency `json:"providerDependencies"`
	Resources            []ModuleResource           `json:"resources"`
}

// ModuleInput is a variable. Default is its default as JSON, "" when it
// has none, and Required is "has no default".
type ModuleInput struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Description string `json:"description"`
	Default     string `json:"default"`
	Required    bool   `json:"required"`
}

// ModuleOutput is an output.
type ModuleOutput struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// ModuleResource is a managed resource.
type ModuleResource struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// ModuleProviderDependency is an entry of required_providers: Namespace
// is the segment of Source before the type, and Version its constraints
// joined with ", ".
type ModuleProviderDependency struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	Source    string `json:"source"`
	Version   string `json:"version"`
}

// Describe reads fsys, a module's source at its project root, as the
// module name: the root, then each directory directly under modules and
// under examples, in path order. A file that does not parse leaves what
// it declares out and is no error, since a version fails only for its
// archive or its tests.
//
// ref: decision 0014 § "Module versions"; Spacelift as observed, 2026-12-20
func Describe(fsys fs.FS, name string) (Metadata, error) {
	wrapped := parsed{FS: tfconfig.WrapFS(fsys)}
	out := Metadata{Root: describeDir(fsys, wrapped, ".", name)}
	var err error
	if out.Submodules, err = describeUnder(fsys, wrapped, "modules"); err != nil {
		return Metadata{}, err
	}
	if out.Examples, err = describeUnder(fsys, wrapped, "examples"); err != nil {
		return Metadata{}, err
	}
	return out, nil
}

// describeUnder describes each directory directly under dir; none when
// dir is absent or a file.
func describeUnder(fsys fs.FS, wrapped tfconfig.FS, dir string) ([]ModuleMetadata, error) {
	if info, err := fs.Stat(fsys, dir); errors.Is(err, fs.ErrNotExist) || (err == nil && !info.IsDir()) {
		return []ModuleMetadata{}, nil
	}
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, err //nolint:wrapcheck // the tree names the read
	}
	out := []ModuleMetadata{}
	for _, e := range entries {
		if e.IsDir() {
			p := path.Join(dir, e.Name())
			out = append(out, describeDir(fsys, wrapped, p, e.Name()))
		}
	}
	slices.SortFunc(out, func(a, b ModuleMetadata) int { return cmp.Compare(a.Path, b.Path) })
	return out, nil
}

// describeDir describes the directory dir as name. Its diagnostics are
// discarded: tfconfig answers what it could read beside them.
func describeDir(fsys fs.FS, wrapped tfconfig.FS, dir, name string) ModuleMetadata {
	out := ModuleMetadata{
		Path: dir, Name: name, Readme: text(fsys, path.Join(dir, "README.md")),
		Changelog: text(fsys, path.Join(dir, "CHANGELOG.md")), Empty: !hasConfig(fsys, dir),
		Inputs: []ModuleInput{}, Outputs: []ModuleOutput{}, Dependencies: []string{},
		ProviderDependencies: []ModuleProviderDependency{}, Resources: []ModuleResource{},
	}
	m, _ := tfconfig.LoadModuleFromFilesystem(wrapped, dir)
	for _, v := range m.Variables {
		in := ModuleInput{Name: v.Name, Type: v.Type, Description: v.Description, Required: v.Required}
		if v.Default != nil {
			// A default tfconfig decoded is a JSON value.
			raw, _ := json.Marshal(v.Default) //nolint:errchkjson // as above
			in.Default = string(raw)
		}
		out.Inputs = append(out.Inputs, in)
	}
	for _, o := range m.Outputs {
		out.Outputs = append(out.Outputs, ModuleOutput{Name: o.Name, Description: o.Description})
	}
	for _, r := range m.ManagedResources {
		out.Resources = append(out.Resources, ModuleResource{Name: r.Name, Type: r.Type})
	}
	for local, req := range m.RequiredProviders {
		// tfconfig adds a requirement with neither for each provider a
		// resource or a provider block implies; required_providers names
		// only the others.
		if req.Source == "" && len(req.VersionConstraints) == 0 {
			continue
		}
		out.ProviderDependencies = append(out.ProviderDependencies, ModuleProviderDependency{
			Name: local, Namespace: namespace(req.Source), Source: req.Source,
			Version: strings.Join(req.VersionConstraints, ", "),
		})
	}
	slices.SortFunc(out.Inputs, func(a, b ModuleInput) int { return cmp.Compare(a.Name, b.Name) })
	slices.SortFunc(out.Outputs, func(a, b ModuleOutput) int { return cmp.Compare(a.Name, b.Name) })
	slices.SortFunc(out.Resources, func(a, b ModuleResource) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Type, b.Type))
	})
	slices.SortFunc(out.ProviderDependencies, func(a, b ModuleProviderDependency) int { return cmp.Compare(a.Name, b.Name) })
	return out
}

// parsed is a tree as tfconfig reads it: a configuration file that does
// not parse is left out of its directory, so none of what it declares is
// described, as Spacelift describes none of it. tfconfig joins paths
// with the OS separator, which an fs.FS refuses, so names are read with
// slashes.
//
// ref: Spacelift as observed, 2026-12-20
type parsed struct{ tfconfig.FS }

func (p parsed) Open(name string) (tfconfig.File, error) {
	return p.FS.Open(filepath.ToSlash(name)) //nolint:wrapcheck // the tree names the read
}

func (p parsed) ReadFile(name string) ([]byte, error) {
	return p.FS.ReadFile(filepath.ToSlash(name)) //nolint:wrapcheck // as above
}

func (p parsed) ReadDir(dir string) ([]os.FileInfo, error) {
	dir = filepath.ToSlash(dir)
	infos, err := p.FS.ReadDir(dir)
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	parser := hclparse.NewParser()
	return slices.DeleteFunc(infos, func(info os.FileInfo) bool {
		name := info.Name()
		if info.IsDir() || (!strings.HasSuffix(name, ".tf") && !strings.HasSuffix(name, ".tf.json")) {
			return false
		}
		data, err := p.FS.ReadFile(path.Join(dir, name))
		if err != nil {
			return true
		}
		var diags hcl.Diagnostics
		if strings.HasSuffix(name, ".json") {
			_, diags = parser.ParseJSON(data, name)
		} else {
			_, diags = parser.ParseHCL(data, name)
		}
		return diags.HasErrors()
	}), nil
}

// namespace is the segment of a provider source before its type:
// hashicorp of hashicorp/aws and of registry.terraform.io/hashicorp/aws.
func namespace(source string) string {
	parts := strings.Split(source, "/")
	if len(parts) < 2 {
		return ""
	}
	return parts[len(parts)-2]
}

// hasConfig reports a .tf or .tf.json file directly in dir.
func hasConfig(fsys fs.FS, dir string) bool {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(entries, func(e fs.DirEntry) bool {
		return !e.IsDir() && (strings.HasSuffix(e.Name(), ".tf") || strings.HasSuffix(e.Name(), ".tf.json"))
	})
}

// text is the file at name, "" when absent.
func text(fsys fs.FS, name string) string {
	data, err := fs.ReadFile(fsys, name)
	if err != nil {
		return ""
	}
	return string(data)
}
