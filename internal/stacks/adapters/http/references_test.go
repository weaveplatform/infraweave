package stackshttp

import (
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
)

// TestUnitRuntimeConfigListsReferencesAsComputed lists each input a
// dependency's reference maps as a computed environment variable whose
// source is the dependency, in name order, whatever the reference's type,
// unless an element of the same name, stored or computed, already wins.
func TestUnitRuntimeConfigListsReferencesAsComputed(t *testing.T) {
	stored := api.ConfigElementWithSource{Element: api.ConfigElement{Id: "REGION", Type: api.ENVIRONMENTVARIABLE}}
	computed := api.ConfigElementWithSource{Element: api.ConfigElement{Id: "TF_VAR_infraweave_run_id", Runtime: true}}
	net := api.StackDependency{Id: "dep-net", References: []api.StackDependencyReference{
		{OutputName: "vpc", InputName: "TF_VAR_vpc", Type: api.ENVIRONMENTVARIABLE},
		{OutputName: "region", InputName: "REGION", Type: api.ENVIRONMENTVARIABLE},
		{OutputName: "config", InputName: "app.json", Type: api.FILEMOUNT},
	}}
	db := api.StackDependency{Id: "dep-db", References: []api.StackDependencyReference{
		{OutputName: "run", InputName: "TF_VAR_infraweave_run_id"},
		{OutputName: "vpc", InputName: "TF_VAR_vpc"},
		{OutputName: "url", InputName: "DB_URL"},
	}}
	got := withReferences([]api.ConfigElementWithSource{stored, computed}, []api.StackDependency{net, db})
	want := []struct{ id, dependency string }{
		{"DB_URL", "dep-db"},
		{"REGION", ""},
		{"TF_VAR_infraweave_run_id", ""},
		{"TF_VAR_vpc", "dep-net"},
		{"app.json", "dep-net"},
	}
	if len(got) != len(want) {
		t.Fatalf("runtimeConfig = %+v", got)
	}
	for i, w := range want {
		e := got[i]
		source := ""
		if e.StackDependency != nil {
			source = e.StackDependency.Id
			if !e.Element.Runtime || e.Element.Type != api.ENVIRONMENTVARIABLE || e.Element.Value != nil {
				t.Errorf("%s's element is %+v", w.id, e.Element)
			}
		}
		if e.Element.Id != w.id || source != w.dependency {
			t.Errorf("element %d is %s from %q, want %s from %q", i, e.Element.Id, source, w.id, w.dependency)
		}
	}
	if same := withReferences([]api.ConfigElementWithSource{stored}, nil); len(same) != 1 {
		t.Errorf("no dependency changed the list: %+v", same)
	}
}
