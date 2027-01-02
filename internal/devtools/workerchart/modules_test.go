package workerchart_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/ext/tryfunc"
	"github.com/hashicorp/hcl/v2/ext/typeexpr"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	ctyyaml "github.com/zclconf/go-cty-yaml"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
	"github.com/zclconf/go-cty/cty/function"
	"github.com/zclconf/go-cty/cty/function/stdlib"
	ctyjson "github.com/zclconf/go-cty/cty/json"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/yaml"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// workerModules are the product worker modules, by cloud, relative to
// the repository.
var workerModules = map[string]string{
	"aws":   "deploy/terraform/modules/workers/aws",
	"azure": "deploy/terraform/modules/workers/azure",
	"gcp":   "deploy/terraform/modules/workers/gcp",
}

// workerModule is a worker module's variables, locals and the chart
// values its helm_release.workers renders.
type workerModule struct {
	variables map[string]*hclsyntax.Block
	locals    map[string]hclsyntax.Expression
	values    hclsyntax.Expression
}

func parseWorkerModule(t *testing.T, dir string) workerModule {
	t.Helper()
	m := workerModule{variables: map[string]*hclsyntax.Block{}, locals: map[string]hclsyntax.Expression{}}
	names, err := fs.Glob(repofiles.FS(t, dir), "*.tf")
	if err != nil || len(names) == 0 {
		t.Fatalf("%s: no .tf files: %v", dir, err)
	}
	for _, name := range names {
		raw, err := repofiles.Read(t, path.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		raw = bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
		f, diags := hclsyntax.ParseConfig(raw, dir+"/"+name, hcl.InitialPos)
		if diags.HasErrors() {
			t.Fatal(diags)
		}
		for _, b := range f.Body.(*hclsyntax.Body).Blocks { //nolint:forcetypeassert // hclsyntax always parses to its own body
			switch {
			case b.Type == "variable":
				m.variables[b.Labels[0]] = b
			case b.Type == "locals":
				for k, a := range b.Body.Attributes {
					m.locals[k] = a.Expr
				}
			case b.Type == "resource" && slices.Equal(b.Labels, []string{"helm_release", "workers"}):
				m.values = b.Body.Attributes["values"].Expr
			}
		}
	}
	if m.values == nil {
		t.Fatalf("%s has no helm_release.workers values", dir)
	}
	return m
}

// moduleFunctions are the Terraform functions the worker modules' locals
// and chart values call, as Terraform defines them.
func moduleFunctions() map[string]function.Function {
	boolList := []function.Parameter{{Name: "list", Type: cty.List(cty.Bool)}}
	return map[string]function.Function{
		"alltrue": function.New(&function.Spec{
			Params: boolList, Type: function.StaticReturnType(cty.Bool),
			Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
				for _, v := range args[0].AsValueSlice() {
					if !v.True() {
						return cty.False, nil
					}
				}
				return cty.True, nil
			},
		}),
		"anytrue": function.New(&function.Spec{
			Params: boolList, Type: function.StaticReturnType(cty.Bool),
			Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
				for _, v := range args[0].AsValueSlice() {
					if v.True() {
						return cty.True, nil
					}
				}
				return cty.False, nil
			},
		}),
		"basename": function.New(&function.Spec{
			Params: []function.Parameter{{Name: "path", Type: cty.String}}, Type: function.StaticReturnType(cty.String),
			Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
				return cty.StringVal(path.Base(args[0].AsString())), nil
			},
		}),
		"can":      tryfunc.CanFunc,
		"concat":   stdlib.ConcatFunc,
		"contains": stdlib.ContainsFunc,
		"distinct": stdlib.DistinctFunc,
		"floor":    stdlib.FloorFunc,
		"join":     stdlib.JoinFunc,
		"length":   stdlib.LengthFunc,
		"lower":    stdlib.LowerFunc,
		"lookup":   stdlib.LookupFunc,
		"merge":    stdlib.MergeFunc,
		"regex":    stdlib.RegexFunc,
		"slice":    stdlib.SliceFunc,
		"split":    stdlib.SplitFunc,
		"startswith": function.New(&function.Spec{
			Params: []function.Parameter{{Name: "string", Type: cty.String}, {Name: "prefix", Type: cty.String}},
			Type:   function.StaticReturnType(cty.Bool),
			Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
				return cty.BoolVal(strings.HasPrefix(args[0].AsString(), args[1].AsString())), nil
			},
		}),
		"values":     stdlib.ValuesFunc,
		"tonumber":   stdlib.MakeToFunc(cty.Number),
		"trimprefix": stdlib.TrimPrefixFunc,
		"try":        tryfunc.TryFunc,
		"yamlencode": ctyyaml.YAMLEncodeFunc,
	}
}

// evaluate returns the module's variables for inputs, each converted to
// its type with its optional attributes' defaults, a variable without an
// input taking its default, the module's context with every local that
// evaluates from them, and the problems its validations report.
func (m workerModule) evaluate(t *testing.T, inputs map[string]any) (*hcl.EvalContext, []string) {
	t.Helper()
	raw, err := json.Marshal(inputs)
	if err != nil {
		t.Fatal(err)
	}
	implied, err := ctyjson.ImpliedType(raw)
	if err != nil {
		t.Fatal(err)
	}
	given, err := ctyjson.Unmarshal(raw, implied)
	if err != nil {
		t.Fatal(err)
	}
	vars := map[string]cty.Value{}
	for name, b := range m.variables {
		ty, defaults, diags := typeexpr.TypeConstraintWithDefaults(b.Body.Attributes["type"].Expr)
		if diags.HasErrors() {
			t.Fatalf("var.%s: %v", name, diags)
		}
		v := cty.DynamicVal
		if given.Type().HasAttribute(name) {
			v = given.GetAttr(name)
		} else if a, ok := b.Body.Attributes["default"]; ok {
			if v, diags = a.Expr.Value(nil); diags.HasErrors() {
				t.Fatalf("var.%s's default: %v", name, diags)
			}
		}
		if defaults != nil && v.IsKnown() && !v.IsNull() {
			v = defaults.Apply(v)
		}
		if v.IsKnown() {
			if v, err = convert.Convert(v, ty); err != nil {
				t.Fatalf("var.%s: %v", name, err)
			}
		}
		vars[name] = v
	}
	ctx := &hcl.EvalContext{Variables: map[string]cty.Value{"var": cty.ObjectVal(vars)}, Functions: moduleFunctions()}
	var problems []string
	for _, name := range slices.Sorted(maps.Keys(m.variables)) {
		for _, v := range m.variables[name].Body.Blocks {
			if v.Type != "validation" {
				continue
			}
			holds, diags := v.Body.Attributes["condition"].Expr.Value(ctx)
			if diags.HasErrors() {
				t.Fatalf("var.%s's validation: %v", name, diags)
			}
			if !holds.IsKnown() {
				continue
			}
			if !holds.True() {
				message, _ := v.Body.Attributes["error_message"].Expr.Value(nil)
				problems = append(problems, message.AsString())
			}
		}
	}
	// A local that reads a data source or a resource never evaluates
	// here; the chart values read none.
	locals := map[string]cty.Value{}
	for progress := true; progress; {
		progress = false
		for name, expr := range m.locals {
			if _, done := locals[name]; done {
				continue
			}
			ctx.Variables["local"] = cty.ObjectVal(locals)
			if v, diags := expr.Value(ctx); !diags.HasErrors() && v.IsWhollyKnown() {
				locals[name], progress = v, true
			}
		}
	}
	ctx.Variables["local"] = cty.ObjectVal(locals)
	return ctx, problems
}

// render is the chart values the worker module of cloud renders for
// inputs: helm_release.workers' one values document.
func renderModule(t *testing.T, cloud string, inputs map[string]any) string {
	t.Helper()
	m := parseWorkerModule(t, workerModules[cloud])
	ctx, problems := m.evaluate(t, inputs)
	if len(problems) > 0 {
		t.Fatalf("%s refuses its inputs: %v", cloud, problems)
	}
	v, diags := m.values.Value(ctx)
	if diags.HasErrors() {
		t.Fatalf("%s's chart values: %v", cloud, diags)
	}
	if !v.Type().IsTupleType() || v.LengthInt() != 1 {
		t.Fatalf("%s renders %#v, want one values document", cloud, v)
	}
	return v.Index(cty.NumberIntVal(0)).AsString()
}

// moduleInputs are a lab deployment's inputs to the worker module of
// cloud, with no launcher identity and two Managed pools that declare no
// identity.
func moduleInputs(cloud string) map[string]any {
	identifiers := map[string]map[string]any{
		"aws": {"account_id": "123456789012", "region": "eu-north-1"},
		"azure": {
			"tenant_id": "00000000-0000-0000-0000-000000000003", "subscription_id": "00000000-0000-0000-0000-00000000000a",
			"location": "uksouth", "resource_group_name": "workers-rg",
		},
		"gcp": {"project_id": "lab-project", "project_number": "000000000000", "location": "europe-north1"},
	}
	cluster := map[string]any{"mode": "create", "name": "iw-workers-lab", "cluster_id": "lab-" + cloud, "kubernetes_version": "1.36"}
	if cloud == "gcp" {
		cluster["node_pool"] = "workers"
	}
	image := "ghcr.io/weaveplatform/infraweave-worker@" + digest
	pool := func(name string, settings map[string]any) map[string]any {
		return map[string]any{
			"resource_name": name, "mode": "Managed", "account": poolAccount, "space": "team", "capacity": 2,
			"credentials_ref": name + "-credentials", "settings": settings,
		}
	}
	quantities := map[string]any{
		"requests": map[string]any{"cpu": "500m", "memory": "1Gi", "ephemeral-storage": "2Gi"},
		"limits":   map[string]any{"cpu": "2", "memory": "4Gi", "ephemeral-storage": "12Gi"},
	}
	return map[string]any{
		"ownership": map[string]any{"owner": "iw-lab-0123456789abcdef", "hosting_environment": "aws", "expires_at": "2026-12-16T12:00:00Z", "labels": map[string]any{}},
		"cloud":     map[string]any{"provider": cloud, "identifiers": identifiers[cloud]},
		"cluster_stage": map[string]any{
			"schema": 1, "kind": "worker-cluster", "owner": "iw-lab-0123456789abcdef", "hosting_environment": "aws", "provider": cloud,
			"id": "cluster", "name": "iw-workers-lab", "endpoint": "https://cluster.example.com", "ca_certificate": "", "owned": true,
			"inventory": []any{},
		},
		"cluster":      cluster,
		"namespace":    map[string]any{"name": "iw-workers", "setup_owned": true},
		"installation": map[string]any{"release_name": "workers", "crds": "owned"},
		"artifacts": map[string]any{
			"revision": "v0.1.0", "controller_image": image, "bootstrap_image": image, "runner_images": map[string]any{"terraform": image},
			"chart": map[string]any{
				"source": "oci://ghcr.io/weaveplatform/charts/infraweave-workers", "version": "0.1.0", "digest": digest,
				"sha256": strings.TrimPrefix(digest, "sha256:"),
			},
		},
		"module_revision":            strings.Repeat("a", 40),
		"server":                     map[string]any{"endpoint": "https://infraweave.example.com", "tls": map[string]any{"system_roots": true}},
		"management_credentials_ref": map[string]any{"name": "management", "id_key": "id", "secret_key": "secret"},
		"pools": []any{
			pool("build", map[string]any{"workerPoolName": "Build"}),
			pool("deploy", map[string]any{"workerPoolName": "Deploy"}),
		},
		"resources": map[string]any{
			"controller": quantities, "runner": quantities,
			"storage": map[string]any{"run_size": "12Gi", "controller_cache": "12Gi"},
		},
	}
}

// moduleGolden is the chart values each worker module renders for
// moduleInputs, as it rendered them before it took a launcher identity.
func moduleGolden(cloud string) string {
	return "internal/devtools/workerchart/testdata/modules/" + cloud + ".yaml"
}

// A module called without a launcher identity renders exactly the values
// it rendered before it took one.
func TestUnitWorkerModulesWithoutALauncherIdentityRenderTheirValuesUnchanged(t *testing.T) {
	for cloud := range workerModules {
		t.Run(cloud, func(t *testing.T) {
			want, err := repofiles.Read(t, moduleGolden(cloud))
			if err != nil {
				t.Fatal(err)
			}
			want = bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))
			for name, inputs := range map[string]map[string]any{
				"absent": moduleInputs(cloud),
				"null":   func() map[string]any { v := moduleInputs(cloud); v["launcher_identity"] = nil; return v }(),
			} {
				if got := renderModule(t, cloud, inputs); got != string(want) {
					t.Errorf("%s: a %s launcher identity renders\n%s\nwant\n%s", cloud, name, got, want)
				}
			}
		})
	}
}

// launcherIdentities are a launcher identity of each worker pool cloud's
// kind, as the lab's deployment roots pass them.
var launcherIdentities = map[string]map[string]any{
	"aws": {
		"aws": map[string]any{"identity": "default"},
		"pool_identity": map[string]any{
			"provider": "AWS_IAM_ROLE", "issuer": "https://0a1b2c3d-4e5f.tokens.sts.global.api.aws",
			"subject": "arn:aws:iam::123456789012:role/infraweave-launcher/iw-workers-launcher",
		},
	},
	"azure": {
		"service_account_annotations": map[string]any{"azure.workload.identity/client-id": "00000000-0000-0000-0000-000000000005"},
		"pod_labels":                  map[string]any{"azure.workload.identity/use": "true"},
		"aws": map[string]any{
			"identity": "azure", "role_arn": "arn:aws:iam::123456789012:role/infraweave-azure/infraweave-azure-launcher",
			"audience": "00000000-0000-0000-0000-000000000004",
		},
		"pool_identity": map[string]any{
			"provider": "KUBERNETES_SERVICE_ACCOUNT", "issuer": "https://oidc.example.com/00000000-0000-0000-0000-000000000003/",
			"subject": "system:serviceaccount:iw-workers:workers-worker-controller",
		},
	},
	"gcp": {
		"service_account_annotations": map[string]any{"iam.gke.io/gcp-service-account": "infraweave-lab-launcher@lab-project.iam.gserviceaccount.com"},
		"aws":                         map[string]any{"identity": "gcp", "role_arn": "arn:aws:iam::123456789012:role/infraweave-gcp/infraweave-gcp-launcher"},
		"pool_identity": map[string]any{
			"provider": "GCP_SERVICE_ACCOUNT", "issuer": "https://accounts.google.com", "subject": "100000000000000000002",
		},
	},
}

// chartValues are a values document decoded.
type chartValues struct {
	ServiceAccount *struct {
		Annotations map[string]string `json:"annotations"`
	} `json:"serviceAccount"`
	Controller map[string]any `json:"controller"`
	Cloud      *struct {
		AWS map[string]string `json:"aws"`
	} `json:"cloud"`
	Pools []struct {
		Name string `json:"name"`
		Spec struct {
			Identity map[string]string `json:"identity"`
		} `json:"spec"`
	} `json:"pools"`
}

// ownIdentity is an identity a pool declares in its settings.
var ownIdentity = map[string]any{"provider": "GCP_SERVICE_ACCOUNT", "issuer": "https://accounts.google.com", "subject": "100000000000000000001"}

// withPoolIdentity sets every pool's settings.identity to identity.
// Terraform converts pools to a list, which needs every pool's settings
// to be of one type, so the pools of one call either all declare an
// identity or none does.
func withPoolIdentity(inputs map[string]any, identity any) map[string]any {
	for _, p := range inputs["pools"].([]any) { //nolint:forcetypeassert // the fixture's shape
		p.(map[string]any)["settings"].(map[string]any)["identity"] = identity //nolint:forcetypeassert // the fixture's shape
	}
	return inputs
}

// A set launcher identity renders the service account's annotations, the
// controller's Pod labels, cloud.aws and the identity of every pool that
// declares none of its own, and the chart installs those values.
func TestUnitWorkerModulesRenderTheLauncherIdentityIntoTheChart(t *testing.T) {
	for cloud, launcher := range launcherIdentities {
		t.Run(cloud, func(t *testing.T) {
			annotations, _ := launcher["service_account_annotations"].(map[string]any)
			labels, _ := launcher["pod_labels"].(map[string]any)
			aws := launcher["aws"].(map[string]any)                                                           //nolint:forcetypeassert // the fixture's shape
			wantAWS := map[string]string{"identity": aws["identity"].(string), "roleArn": "", "audience": ""} //nolint:forcetypeassert // the fixture's shape
			if arn, ok := aws["role_arn"].(string); ok {
				wantAWS["roleArn"] = arn
			}
			if audience, ok := aws["audience"].(string); ok {
				wantAWS["audience"] = audience
			}
			for name, c := range map[string]struct {
				inputs map[string]any
				want   map[string]any
			}{
				"pools without an identity":  {moduleInputs(cloud), launcher["pool_identity"].(map[string]any)},                        //nolint:forcetypeassert // the fixture's shape
				"pools with a null identity": {withPoolIdentity(moduleInputs(cloud), nil), launcher["pool_identity"].(map[string]any)}, //nolint:forcetypeassert // the fixture's shape
				"pools with their own":       {withPoolIdentity(moduleInputs(cloud), ownIdentity), ownIdentity},
			} {
				c.inputs["launcher_identity"] = launcher
				rendered := renderModule(t, cloud, c.inputs)
				var got chartValues
				if err := yaml.Unmarshal([]byte(rendered), &got); err != nil {
					t.Fatal(err)
				}
				if got.ServiceAccount == nil || !maps.Equal(got.ServiceAccount.Annotations, stringMap(annotations)) {
					t.Errorf("%s: serviceAccount = %+v, want the annotations %v", name, got.ServiceAccount, annotations)
				}
				if podLabels, _ := got.Controller["podLabels"].(map[string]any); !maps.Equal(stringMap(podLabels), stringMap(labels)) {
					t.Errorf("%s: controller.podLabels = %v, want %v", name, got.Controller["podLabels"], labels)
				}
				if got.Cloud == nil || !maps.Equal(got.Cloud.AWS, wantAWS) {
					t.Errorf("%s: cloud = %+v, want aws %v", name, got.Cloud, wantAWS)
				}
				if len(got.Pools) != 2 {
					t.Fatalf("%s: %d pools rendered, want 2", name, len(got.Pools))
				}
				for _, p := range got.Pools {
					if !maps.Equal(p.Spec.Identity, stringMap(c.want)) {
						t.Errorf("%s: pool %s's identity = %v, want %v", name, p.Name, p.Spec.Identity, c.want)
					}
				}
				installed(t, cloud, rendered, annotations, labels, wantAWS)
			}
		})
	}
}

// A module refuses a launcher identity whose pool identity names a
// provider the WorkerPool CRD does not know, or whose AWS identity the
// chart does not know.
func TestUnitWorkerModulesRefuseAnInvalidLauncherIdentity(t *testing.T) {
	for cloud := range workerModules {
		t.Run(cloud, func(t *testing.T) {
			m := parseWorkerModule(t, workerModules[cloud])
			for name, launcher := range map[string]map[string]any{
				"an unknown provider":     {"pool_identity": map[string]any{"provider": "OIDC", "issuer": "https://issuer.example", "subject": "s"}},
				"an empty issuer":         {"pool_identity": map[string]any{"provider": "AWS_IAM_ROLE", "issuer": "", "subject": "s"}},
				"an empty subject":        {"pool_identity": map[string]any{"provider": "AWS_IAM_ROLE", "issuer": "https://issuer.example", "subject": ""}},
				"an unknown AWS identity": {"aws": map[string]any{"identity": "aws"}},
			} {
				inputs := moduleInputs(cloud)
				inputs["launcher_identity"] = launcher
				if _, problems := m.evaluate(t, inputs); len(problems) == 0 {
					t.Errorf("%s: a launcher identity with %s is admitted", cloud, name)
				}
			}
			for _, launcher := range launcherIdentities {
				inputs := moduleInputs(cloud)
				inputs["launcher_identity"] = launcher
				if _, problems := m.evaluate(t, inputs); len(problems) > 0 {
					t.Errorf("%s refuses %v: %v", cloud, launcher, problems)
				}
			}
		})
	}
}

// stringMap is a map of strings as a decoded JSON or YAML object holds it.
func stringMap(m map[string]any) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = fmt.Sprint(v)
	}
	return out
}

// installed renders the chart with a module's values, as helm_release
// installs them, and checks the controller's service account annotations,
// its Pod's labels, its AWS identity and every WorkerPool's identity.
func installed(t *testing.T, cloud, rendered string, annotations, labels map[string]any, aws map[string]string) {
	t.Helper()
	var vals map[string]any
	if err := yaml.Unmarshal([]byte(rendered), &vals); err != nil {
		t.Fatal(err)
	}
	const namespace, name = "iw-workers", "workers-worker-controller"
	rel, err := render(t, "workers", namespace, vals)
	if err != nil {
		t.Fatalf("%s: the chart refuses the module's values: %v", cloud, err)
	}
	all := objects(t, rel)
	sa := decode[*corev1.ServiceAccount](t, find(t, all, "ServiceAccount", namespace, name))
	for k, v := range annotations {
		if sa.Annotations[k] != v {
			t.Errorf("%s: the service account's annotations = %v, want %s: %v", cloud, sa.Annotations, k, v)
		}
	}
	dep := decode[*appsv1.Deployment](t, find(t, all, "Deployment", namespace, name))
	for k, v := range labels {
		if dep.Spec.Template.Labels[k] != v {
			t.Errorf("%s: the controller Pod's labels = %v, want %s: %v", cloud, dep.Spec.Template.Labels, k, v)
		}
	}
	config := decode[*corev1.ConfigMap](t, find(t, all, "ConfigMap", namespace, name)).Data["worker-controller.yaml"]
	// The controller's file spells its keys in snake case.
	var settings map[string]map[string]any
	if err := yaml.Unmarshal([]byte(config), &settings); err != nil {
		t.Fatal(err)
	}
	cloudSettings, _ := settings["worker_controller"]["cloud"].(map[string]any)
	awsSettings, _ := cloudSettings["aws"].(map[string]any)
	got := map[string]string{}
	for k, v := range awsSettings {
		got[k], _ = v.(string)
	}
	if got["identity"] != aws["identity"] || got["role_arn"] != aws["roleArn"] || got["audience"] != aws["audience"] {
		t.Errorf("%s: the controller's AWS identity = %+v, want %v", cloud, got, aws)
	}
	pools := 0
	for _, o := range all {
		if o.kind != "WorkerPool" {
			continue
		}
		pools++
		var pool struct {
			Spec struct {
				Identity map[string]string `json:"identity"`
			} `json:"spec"`
		}
		if err := yaml.Unmarshal(o.raw, &pool); err != nil {
			t.Fatal(err)
		}
		if len(pool.Spec.Identity) != 3 {
			t.Errorf("%s: WorkerPool %s declares the identity %v", cloud, o.name, pool.Spec.Identity)
		}
	}
	if pools != 2 {
		t.Errorf("%s: the chart renders %d WorkerPools, want 2", cloud, pools)
	}
}

// poolSpecNames is the spec.workerPoolName each rendered pool carries, by pool name.
// A pool without one maps to the empty string.
func poolSpecNames(t *testing.T, rendered string) map[string]string {
	t.Helper()
	var got struct {
		Pools []struct {
			Name string `json:"name"`
			Spec struct {
				Name string `json:"workerPoolName"`
			} `json:"spec"`
		} `json:"pools"`
	}
	if err := yaml.Unmarshal([]byte(rendered), &got); err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	for _, p := range got.Pools {
		names[p.Name] = p.Spec.Name
	}
	return names
}

// The WorkerPool CRD requires a Managed pool's spec.workerPoolName, so a Managed
// pool whose settings carry no name is named after its resource, and a
// name in settings wins.
func TestUnitWorkerModulesNameAManagedPoolAfterItsResourceUnlessSettingsNameIt(t *testing.T) {
	for cloud := range workerModules {
		t.Run(cloud, func(t *testing.T) {
			inputs := moduleInputs(cloud)
			pools := inputs["pools"].([]any)                                                   //nolint:forcetypeassert // the fixture's shape
			pools[0].(map[string]any)["settings"] = map[string]any{}                           //nolint:forcetypeassert // the fixture's shape
			pools[1].(map[string]any)["settings"] = map[string]any{"workerPoolName": "Deploy"} //nolint:forcetypeassert // the fixture's shape
			got := poolSpecNames(t, renderModule(t, cloud, inputs))
			if want := map[string]string{"build": "build", "deploy": "Deploy"}; !maps.Equal(got, want) {
				t.Errorf("spec names = %v, want %v", got, want)
			}
		})
	}
}

// A module refuses at plan time the pool shapes the WorkerPool CRD
// refuses at install: an Existing or Public pool without a pool_id, and
// a Managed pool with one.
func TestUnitWorkerModulesRefuseAPoolWhosePoolIDContradictsItsMode(t *testing.T) {
	for cloud := range workerModules {
		t.Run(cloud, func(t *testing.T) {
			m := parseWorkerModule(t, workerModules[cloud])
			for name, edit := range map[string]func(pool map[string]any){
				"an Existing pool without pool_id": func(pool map[string]any) { pool["mode"] = "Existing" },
				"a Public pool without pool_id": func(pool map[string]any) {
					pool["mode"] = "Public"
					delete(pool, "account")
					delete(pool, "space")
				},
				"a Managed pool with pool_id": func(pool map[string]any) { pool["pool_id"] = "pool-0001" },
			} {
				inputs := moduleInputs(cloud)
				edit(inputs["pools"].([]any)[0].(map[string]any)) //nolint:forcetypeassert // the fixture's shape
				if _, problems := m.evaluate(t, inputs); len(problems) == 0 {
					t.Errorf("%s: %s is admitted", cloud, name)
				}
			}
			inputs := moduleInputs(cloud)
			pool := inputs["pools"].([]any)[0].(map[string]any) //nolint:forcetypeassert // the fixture's shape
			pool["mode"], pool["pool_id"] = "Existing", "pool-0001"
			pool["settings"] = map[string]any{}
			if _, problems := m.evaluate(t, inputs); len(problems) > 0 {
				t.Errorf("%s refuses an Existing pool with pool_id: %v", cloud, problems)
			}
		})
	}
}

// A pool's settings.name is no WorkerPool field, so a module refuses it
// with a message that points at settings.workerPoolName; so is a
// workerPoolName on an Existing or Public pool, which the CRD refuses.
func TestUnitWorkerModulesRefuseASettingsNameAndAWorkerPoolNameOnAnExistingPool(t *testing.T) {
	for cloud := range workerModules {
		t.Run(cloud, func(t *testing.T) {
			m := parseWorkerModule(t, workerModules[cloud])
			inputs := moduleInputs(cloud)
			inputs["pools"].([]any)[0].(map[string]any)["settings"] = map[string]any{"name": "Build"} //nolint:forcetypeassert // the fixture's shape
			_, problems := m.evaluate(t, inputs)
			if len(problems) != 1 || !strings.Contains(problems[0], "settings.workerPoolName") {
				t.Errorf("%s: settings.name gives %v, want one problem naming settings.workerPoolName", cloud, problems)
			}
			inputs = moduleInputs(cloud)
			pool := inputs["pools"].([]any)[0].(map[string]any) //nolint:forcetypeassert // the fixture's shape
			pool["mode"], pool["pool_id"] = "Existing", "pool-0001"
			if _, problems := m.evaluate(t, inputs); len(problems) == 0 {
				t.Errorf("%s: an Existing pool with settings.workerPoolName is admitted", cloud)
			}
		})
	}
}
