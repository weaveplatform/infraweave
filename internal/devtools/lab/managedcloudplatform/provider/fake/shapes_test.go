package fake_test

import (
	"encoding/json"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// module is the outputs, locals and variable types a Terraform directory
// declares.
type module struct {
	outputs, locals, variables map[string]hclsyntax.Expression
}

// parse reads every .tf file of dir, relative to the repository.
func parse(t *testing.T, dir string) module {
	t.Helper()
	m := module{outputs: map[string]hclsyntax.Expression{}, locals: map[string]hclsyntax.Expression{}, variables: map[string]hclsyntax.Expression{}}
	entries, err := fs.ReadDir(repofiles.FS(t, dir), ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".tf") {
			continue
		}
		src, err := repofiles.Read(t, path.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		f, diags := hclsyntax.ParseConfig(src, e.Name(), hcl.InitialPos)
		if diags.HasErrors() {
			t.Fatalf("%s/%s: %v", dir, e.Name(), diags)
		}
		for _, b := range f.Body.(*hclsyntax.Body).Blocks {
			switch b.Type {
			case "output":
				m.outputs[b.Labels[0]] = b.Body.Attributes["value"].Expr
			case "variable":
				if a, ok := b.Body.Attributes["type"]; ok {
					m.variables[b.Labels[0]] = a.Expr
				}
			case "locals":
				for name, a := range b.Body.Attributes {
					m.locals[name] = a.Expr
				}
			}
		}
	}
	return m
}

// keys are the object keys anywhere in expr; with resolve, a local value
// expr refers to adds its own keys, and a variable it refers to the keys
// its type declares.
func (m module) keys(expr hclsyntax.Expression, resolve bool) map[string]bool {
	out := map[string]bool{}
	seen := map[string]bool{}
	var walk func(hclsyntax.Expression)
	walk = func(expr hclsyntax.Expression) {
		_ = hclsyntax.VisitAll(expr, func(n hclsyntax.Node) hcl.Diagnostics {
			switch n := n.(type) {
			case *hclsyntax.ObjectConsExpr:
				for _, item := range n.Items {
					if v, diags := item.KeyExpr.Value(nil); !diags.HasErrors() && v.Type() == cty.String {
						out[v.AsString()] = true
					}
				}
			case *hclsyntax.ScopeTraversalExpr:
				scope := map[string]map[string]hclsyntax.Expression{"local": m.locals, "var": m.variables}[n.Traversal.RootName()]
				if resolve && scope != nil && len(n.Traversal) > 1 {
					if attr, ok := n.Traversal[1].(hcl.TraverseAttr); ok && !seen[n.Traversal.RootName()+"."+attr.Name] && scope[attr.Name] != nil {
						seen[n.Traversal.RootName()+"."+attr.Name] = true
						walk(scope[attr.Name])
					}
				}
			}
			return nil
		})
	}
	walk(expr)
	return out
}

// subdirectories are the directories directly below dir.
func subdirectories(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := fs.ReadDir(repofiles.FS(t, dir), ".")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, path.Join(dir, e.Name()))
		}
	}
	return out
}

// jsonKeys are the object keys anywhere in a JSON value.
func jsonKeys(v any, out map[string]bool) map[string]bool {
	switch v := v.(type) {
	case map[string]any:
		for k, item := range v {
			out[k] = true
			jsonKeys(item, out)
		}
	case []any:
		for _, item := range v {
			jsonKeys(item, out)
		}
	}
	return out
}

func sorted(m map[string]bool) []string { return slices.Sorted(maps.Keys(m)) }

func TestUnitFixtureRootsPrintTheRealOutputShapes(t *testing.T) {
	// The real roots and modules each fixture output imitates: every
	// hosting root under test/terraform/cloud that declares the output, and
	// every cloud's worker module.
	var hosting []string
	for _, dir := range subdirectories(t, "test/terraform/cloud") {
		if _, ok := parse(t, dir).outputs["platform"]; ok {
			hosting = append(hosting, dir)
		}
	}
	modules := subdirectories(t, "deploy/terraform/modules/workers")
	// The lab's worker pool deployment roots print the launchers' identity
	// the module renders.
	deployments := make([]string, 0, len(modules))
	for _, m := range modules {
		deployments = append(deployments, path.Join("test/terraform/cloud/workers", path.Base(m), "deployment"))
	}
	clusters := make([]string, 0, len(modules))
	for _, m := range modules {
		clusters = append(clusters, path.Join(m, "cluster"))
	}
	// The run-sources root is one for every cloud: the repository lives
	// in the test GitHub organization, whichever cloud hosts the run.
	sources := []string{"test/terraform/hosted-vcs-providers/github-run-sources"}
	// Each run-deploys-into cloud has its own relying-party root.
	federation := subdirectories(t, "test/terraform/cloud/credential-federation")
	imitated := map[string]map[string][]string{
		fake.RootHosting:              {"platform": hosting, "inventory": hosting},
		fake.RootCluster:              {"cluster": clusters},
		fake.RootPoolDeployment:       {"hosting": modules, "launcher_identity": deployments},
		fake.RootRunSources:           {"sources": sources, "inventory": sources},
		fake.RootCredentialFederation: {"relying_parties": federation, "inventory": federation},
	}
	roots := map[string][]string{
		fake.RootHosting: {"platform", "inventory"}, fake.RootCluster: {"cluster"}, fake.RootPoolDeployment: {"hosting", "launcher_identity"},
		fake.RootRunSources:           {"sources", "inventory"},
		fake.RootCredentialFederation: {"relying_parties", "inventory"},
	}
	cloud := &fake.Cloud{Directory: t.TempDir()}
	p := fake.New("fake", cloud)
	tf := &fake.Terraform{Cloud: cloud}
	for _, kind := range fake.RootKinds {
		fixture := parse(t, fake.Root(kind))
		st := stage(t, tf, kind)
		up(t, st, p, kind)
		printed, err := st.Outputs(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		variables, err := json.Marshal(variablesOf(p, kind, owner))
		if err != nil {
			t.Fatal(err)
		}
		var passed any
		if err := json.Unmarshal(variables, &passed); err != nil {
			t.Fatal(err)
		}
		passedKeys := jsonKeys(passed, map[string]bool{})
		for _, output := range roots[kind] {
			expr, ok := fixture.outputs[output]
			if !ok {
				t.Fatalf("%s declares no output %s", kind, output)
			}
			declared := fixture.keys(expr, false)
			if kind != fake.RootRunSources && len(imitated[kind][output]) < 3 {
				t.Fatalf("found %v declaring %s, want a root or module of every cloud", imitated[kind][output], output)
			}
			// Each cloud's relying parties hand a run a principal of that
			// cloud's shape, so the fixture's keys are held to the keys
			// some relying-party root declares.
			some := map[string]bool{}
			for _, dir := range imitated[kind][output] {
				r := parse(t, dir)
				want := r.keys(r.outputs[output], true)
				maps.Copy(some, want)
				for k := range declared {
					if !want[k] && kind != fake.RootCredentialFederation {
						t.Errorf("%s's %s output prints %s, which %s does not declare", kind, output, k, dir)
					}
				}
			}
			for k := range declared {
				if !some[k] {
					t.Errorf("%s's %s output prints %s, which no root of %v declares", kind, output, k, imitated[kind][output])
				}
			}
			var value any
			if err := json.Unmarshal(printed[output], &value); err != nil {
				t.Fatal(err)
			}
			got := jsonKeys(value, map[string]bool{})
			for k := range declared {
				if !got[k] {
					t.Errorf("fake.Terraform's %s %s output lacks %s, which the fixture root prints", kind, output, k)
				}
			}
			for k := range got {
				if !declared[k] && !passedKeys[k] {
					t.Errorf("fake.Terraform's %s %s output prints %s, which the fixture root does not", kind, output, k)
				}
			}
			t.Logf("%s %s: %v", kind, output, sorted(declared))
		}
		if len(printed) != len(roots[kind]) {
			t.Errorf("fake.Terraform's %s prints %d outputs, want %v", kind, len(printed), roots[kind])
		}
	}
}
