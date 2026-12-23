package modulemetadata_test

import (
	"errors"
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/weaveplatform/infraweave/internal/iac/modulemetadata"
)

var errUnreadable = errors.New("unreadable")

// unreadable is a tree whose directory dir lists nothing and whose file
// file reads nothing, each failing instead.
type unreadable struct {
	fstest.MapFS
	dir, file string
}

func (u unreadable) ReadDir(name string) ([]fs.DirEntry, error) {
	if name == u.dir {
		return nil, errUnreadable
	}
	return u.MapFS.ReadDir(name)
}

func (u unreadable) ReadFile(name string) ([]byte, error) {
	if name == u.file {
		return nil, errUnreadable
	}
	return u.MapFS.ReadFile(name)
}

func (u unreadable) Open(name string) (fs.File, error) {
	if name == u.dir || name == u.file {
		return nil, errUnreadable
	}
	return u.MapFS.Open(name)
}

// TestUnitModuleMetadataOfAnUnreadableTree checks that a submodules or an
// examples directory that does not list fails the description, rather
// than describing a module with none, and that a file or a directory
// under one that does not read leaves only itself out.
func TestUnitModuleMetadataOfAnUnreadableTree(t *testing.T) {
	files := fstest.MapFS{
		"main.tf":                  {Data: []byte("variable \"cidr\" {}\n")},
		"outputs.tf":               {Data: []byte("output \"id\" { value = 1 }\n")},
		"modules/subnet/main.tf":   {Data: []byte("variable \"zone\" {}\n")},
		"examples/default/main.tf": {Data: []byte("variable \"name\" {}\n")},
	}
	for _, dir := range []string{"modules", "examples"} {
		if _, err := modulemetadata.Describe(unreadable{MapFS: files, dir: dir}, "vpc"); !errors.Is(err, errUnreadable) {
			t.Errorf("Describe with %s unlistable = %v, want its error", dir, err)
		}
	}
	md, err := modulemetadata.Describe(unreadable{MapFS: files, file: "outputs.tf"}, "vpc")
	if err != nil || len(md.Root.Inputs) != 1 || len(md.Root.Outputs) != 0 {
		t.Errorf("Describe with outputs.tf unreadable = %+v, %v; want main.tf's input alone", md.Root, err)
	}
	md, err = modulemetadata.Describe(unreadable{MapFS: files, dir: "modules/subnet"}, "vpc")
	if err != nil || len(md.Submodules) != 1 || !md.Submodules[0].Empty || len(md.Submodules[0].Inputs) != 0 {
		t.Errorf("Describe with a submodule unlistable = %+v, %v; want it empty", md.Submodules, err)
	}
}

// TestUnitModuleMetadataProviderSourceWithoutANamespace checks that a
// provider source of one segment has no namespace.
func TestUnitModuleMetadataProviderSourceWithoutANamespace(t *testing.T) {
	md, err := modulemetadata.Describe(fstest.MapFS{"main.tf": {Data: []byte(
		"terraform {\n  required_providers {\n    aws = {\n      source = \"aws\"\n    }\n  }\n}\n",
	)}}, "vpc")
	if err != nil || len(md.Root.ProviderDependencies) != 1 || md.Root.ProviderDependencies[0].Namespace != "" {
		t.Errorf("the providers = %+v, %v; want one with no namespace", md.Root.ProviderDependencies, err)
	}
}
