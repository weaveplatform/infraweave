package runnerimage

import (
	"reflect"
	"strings"
	"testing"
)

func TestUnitReadInputsRefusesEachInvalidInput(t *testing.T) {
	for _, c := range []struct {
		name string
		edit func(map[string]any)
		want string
	}{
		{"schema", func(m map[string]any) { m["schema"] = 2 }, "unsupported input schema or revision"},
		{"revision", func(m map[string]any) { m["revision"] = 0 }, "unsupported input schema or revision"},
		{"base", func(m map[string]any) { m["base"] = "alpine:3.25.0" }, "base must have a version and digest"},
		{"version", func(m map[string]any) { object(m, "tools", "pulumi")["version"] = "3.279.0-rc.1" }, "pulumi: not a stable version"},
		{"checksum", func(m map[string]any) {
			object(m, "tools", "pulumi", "sha256")["pulumi-v3.279.0-linux-x64.tar.gz"] = strings.Repeat("A", 64)
		}, "pulumi: invalid SHA-256"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := copyRepository(t, t.TempDir())
			editJSON(t, root, Directory+"/versions.json", c.edit)
			_, err := ReadInputs(root)
			wantError(t, c.name, err, c.want)
		})
	}
	root := t.TempDir()
	_, err := ReadInputs(root)
	wantError(t, "no versions.json", err, "versions.json")
	writeFile(t, root, Directory+"/versions.json", "{")
	_, err = ReadInputs(root)
	wantError(t, "malformed versions.json", err, "versions.json")
}

func TestUnitTagOfTestSupportIsTheRevision(t *testing.T) {
	in := Inputs{Revision: 7, Tools: map[string]Tool{"pulumi": {Version: "3.1.0"}}}
	for _, c := range []struct{ kind, version, want string }{
		{"test-support", "", "r7"},
		{"test-support", "1.2.3", "r7"},
		{"pulumi", "", "3.1.0-r7"},
		{"pulumi", "3.0.0", "3.0.0-r7"},
	} {
		if got := in.Tag(c.kind, c.version); got != c.want {
			t.Errorf("Tag(%s, %q) = %s; want %s", c.kind, c.version, got, c.want)
		}
	}
}

func TestUnitMatrixListsEveryKindThenTheCohortsWithoutTerragrunt(t *testing.T) {
	in := Inputs{
		Revision: 3,
		Tools: map[string]Tool{
			"terraform": {Version: "1.9.0"}, "opentofu": {Version: "1.8.0"}, "pulumi": {Version: "3.1.0"},
			"ansible": {Version: "2.22.1"}, "terragrunt": {Version: "0.1.0"},
		},
		Cohorts: map[string][]Tool{
			"terragrunt": {{Version: "0.0.9"}},
			"terraform":  {{Version: "1.6.6"}, {Version: "1.5.7"}},
			"ansible":    {{Version: "2.21.7"}},
		},
	}
	want := []Candidate{
		{Kind: "terraform", Tag: "1.9.0-r3", ID: "terraform", Version: "1.9.0"},
		{Kind: "opentofu", Tag: "1.8.0-r3", ID: "opentofu", Version: "1.8.0"},
		{Kind: "pulumi", Tag: "3.1.0-r3", ID: "pulumi", Version: "3.1.0"},
		{Kind: "ansible", Tag: "2.22.1-r3", ID: "ansible", Version: "2.22.1"},
		{Kind: "test-support", Tag: "r3", ID: "test-support", Version: ""},
		{Kind: "ansible", Tag: "2.21.7-r3", ID: "ansible-2.21.7", Version: "2.21.7"},
		{Kind: "terraform", Tag: "1.6.6-r3", ID: "terraform-1.6.6", Version: "1.6.6"},
		{Kind: "terraform", Tag: "1.5.7-r3", ID: "terraform-1.5.7", Version: "1.5.7"},
	}
	if got := in.Matrix(); !reflect.DeepEqual(got, want) {
		t.Errorf("Matrix() =\n%+v\nwant\n%+v", got, want)
	}
}
