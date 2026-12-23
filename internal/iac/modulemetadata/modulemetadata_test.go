package modulemetadata_test

import (
	"reflect"
	"testing"
	"testing/fstest"

	"github.com/weaveplatform/infraweave/internal/iac/modulemetadata"
)

// TestUnitModuleMetadataDescribesRootSubmodulesAndExamples checks that a
// module's source is described as its root, each directory under
// modules and each under examples, with the values Spacelift answers.
//
// ref: report 15 § 6.6; Spacelift as observed, 2026-12-20
func TestUnitModuleMetadataDescribesRootSubmodulesAndExamples(t *testing.T) {
	t.Run("root, submodules and examples", func(t *testing.T) {
		fsys := fstest.MapFS{
			"main.tf": {Data: []byte(`
terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = ">= 5.0"
    }
  }
}

variable "cidr" {
  type        = string
  description = "The VPC's CIDR block."
}

variable "name" {
  default = "vpc"
}

output "id" {
  description = "The VPC's ID."
  value       = null_resource.this.id
}

resource "null_resource" "this" {}

module "subnet" {
  source = "./modules/subnet"
}
`)},
			"README.md":                {Data: []byte("# vpc\n")},
			"CHANGELOG.md":             {Data: []byte("## 0.1.0\n")},
			"modules/subnet/main.tf":   {Data: []byte("variable \"cidr\" {}\n")},
			"examples/basic/main.tf":   {Data: []byte("module \"vpc\" {\n  source = \"../..\"\n}\n")},
			"examples/notes/README.md": {Data: []byte("Notes only.\n")},
			"docs/guide.md":            {Data: []byte("# guide\n")},
		}
		got, err := modulemetadata.Describe(fsys, "vpc")
		if err != nil {
			t.Fatalf("Describe = %v", err)
		}
		root := modulemetadata.ModuleMetadata{
			Path: ".", Name: "vpc", Readme: "# vpc\n", Changelog: "## 0.1.0\n",
			Inputs: []modulemetadata.ModuleInput{
				{Name: "cidr", Type: "string", Description: "The VPC's CIDR block.", Default: "", Required: true},
				{Name: "name", Description: "", Default: `"vpc"`, Required: false},
			},
			Outputs:      []modulemetadata.ModuleOutput{{Name: "id", Description: "The VPC's ID."}},
			Dependencies: []string{},
			ProviderDependencies: []modulemetadata.ModuleProviderDependency{
				{Name: "aws", Namespace: "hashicorp", Source: "hashicorp/aws", Version: ">= 5.0"},
			},
			Resources: []modulemetadata.ModuleResource{{Name: "this", Type: "null_resource"}},
		}
		if !reflect.DeepEqual(got.Root, root) {
			t.Errorf("root = %+v\nwant %+v", got.Root, root)
		}
		if len(got.Submodules) != 1 || got.Submodules[0].Path != "modules/subnet" || got.Submodules[0].Name != "subnet" ||
			len(got.Submodules[0].Inputs) != 1 || got.Submodules[0].Inputs[0].Name != "cidr" {
			t.Errorf("submodules = %+v, want modules/subnet named subnet with the input cidr", got.Submodules)
		}
		if len(got.Examples) != 2 {
			t.Fatalf("examples = %+v, want basic and notes", got.Examples)
		}
		if e := got.Examples[0]; e.Path != "examples/basic" || e.Name != "basic" || e.Empty {
			t.Errorf("the first example = %+v, want examples/basic named basic, not empty", e)
		}
		if e := got.Examples[1]; e.Path != "examples/notes" || e.Name != "notes" || !e.Empty || e.Readme != "Notes only.\n" {
			t.Errorf("the second example = %+v, want examples/notes named notes, empty, with its README", e)
		}
	})
	t.Run("a source that does not parse", func(t *testing.T) {
		got, err := modulemetadata.Describe(fstest.MapFS{
			"main.tf": {Data: []byte("variable \"cidr\" {\n  type = \n")},
		}, "vpc")
		if err != nil {
			t.Fatalf("Describe = %v, want a partial description", err)
		}
		if got.Root.Empty || len(got.Root.Inputs) != 0 {
			t.Errorf("root = %+v, want not empty with no inputs", got.Root)
		}
	})
	t.Run("other sources and values", func(t *testing.T) {
		got, err := modulemetadata.Describe(fstest.MapFS{
			"main.tf.json": {Data: []byte(`{"variable": {"size": {"default": 3}}}`)},
			"versions.tf":  {Data: []byte("terraform {\n  required_providers {\n    null = \">= 3.0\"\n  }\n}\n")},
			"modules":      {Data: []byte("not a directory\n")},
			"broken.tf":    {Data: []byte("variable {\n")},
		}, "vpc")
		if err != nil {
			t.Fatalf("Describe = %v", err)
		}
		inputs := []modulemetadata.ModuleInput{{Name: "size", Default: "3"}}
		if !reflect.DeepEqual(got.Root.Inputs, inputs) {
			t.Errorf("root.inputs = %+v, want %+v", got.Root.Inputs, inputs)
		}
		providers := []modulemetadata.ModuleProviderDependency{{Name: "null", Version: ">= 3.0"}}
		if !reflect.DeepEqual(got.Root.ProviderDependencies, providers) {
			t.Errorf("root.providerDependencies = %+v, want %+v", got.Root.ProviderDependencies, providers)
		}
		if len(got.Submodules) != 0 {
			t.Errorf("submodules = %+v, want none for a file named modules", got.Submodules)
		}
	})
	t.Run("module blocks are no dependencies", func(t *testing.T) {
		got, err := modulemetadata.Describe(fstest.MapFS{
			"main.tf": {Data: []byte(`
module "label" {
  source  = "cloudposse/label/null"
  version = "0.25.0"
}

module "git" {
  source = "git::https://example.com/net.git"
}

module "x" {
  source = "./modules/x"
}
`)},
			"modules/x/main.tf": {Data: []byte("variable \"name\" {}\n")},
		}, "vpc")
		if err != nil {
			t.Fatalf("Describe = %v", err)
		}
		if !reflect.DeepEqual(got.Root.Dependencies, []string{}) {
			t.Errorf("root.dependencies = %#v, want []", got.Root.Dependencies)
		}
		if !reflect.DeepEqual(got.Root.ProviderDependencies, []modulemetadata.ModuleProviderDependency{}) {
			t.Errorf("root.providerDependencies = %#v, want []", got.Root.ProviderDependencies)
		}
		if len(got.Submodules) != 1 || got.Submodules[0].Path != "modules/x" || got.Submodules[0].Name != "x" ||
			!reflect.DeepEqual(got.Submodules[0].Dependencies, []string{}) {
			t.Errorf("submodules = %+v, want modules/x named x with no dependencies", got.Submodules)
		}
	})
}
