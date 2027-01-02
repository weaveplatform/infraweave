package bootstrap_test

import (
	"bytes"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/bootstrap"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// serverClouds are the hosting environments whose servers run as a stable
// identity, each with its workers-identity root.
var serverClouds = []string{"aws", "azure", "gcp"}

// rootFile is one parsed .tf file of a root.
type rootFile struct {
	name string
	raw  []byte
	body *hclsyntax.Body
}

// parseRoot parses every .tf file of the root at dir, below
// bootstrap.RootsDirectory.
func parseRoot(t *testing.T, dir string) []rootFile {
	t.Helper()
	fsys := repofiles.FS(t, path.Join(bootstrap.RootsDirectory, dir))
	names, err := fs.Glob(fsys, "*.tf")
	if err != nil || len(names) == 0 {
		t.Fatalf("%s: no .tf files: %v", dir, err)
	}
	out := make([]rootFile, 0, len(names))
	for _, name := range names {
		raw, err := fs.ReadFile(fsys, name)
		if err != nil {
			t.Fatal(err)
		}
		// A Windows checkout ends its lines with CRLF; the byte offsets
		// below are read from the LF text.
		raw = bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
		file, diags := hclsyntax.ParseConfig(raw, dir+"/"+name, hcl.InitialPos)
		if diags.HasErrors() {
			t.Fatal(diags)
		}
		out = append(out, rootFile{name: name, raw: raw, body: file.Body.(*hclsyntax.Body)}) //nolint:forcetypeassert // hclsyntax always parses to its own body
	}
	return out
}

// local is the expression of the root's local name.
func local(t *testing.T, files []rootFile, dir, name string) hclsyntax.Expression {
	t.Helper()
	for _, f := range files {
		for _, b := range f.body.Blocks {
			if a, ok := b.Body.Attributes[name]; b.Type == "locals" && ok {
				return a.Expr
			}
		}
	}
	t.Fatalf("%s has no local %s", dir, name)
	return nil
}

// block is the root's block of type with labels.
func block(files []rootFile, typ string, labels ...string) (*hclsyntax.Block, bool) {
	for _, f := range files {
		for _, b := range f.body.Blocks {
			if b.Type == typ && slices.Equal(b.Labels, labels) {
				return b, true
			}
		}
	}
	return nil, false
}

func TestUnitEachHostingRootWritesTheThreeCloudSections(t *testing.T) {
	str := cty.StringVal
	identity := cty.ObjectVal(map[string]cty.Value{
		"aws": cty.ObjectVal(map[string]cty.Value{"identity": str("azure"), "role_arn": str("arn:aws:iam::123456789012:role/r"), "audience": cty.NullVal(cty.String)}),
		"azure": cty.ObjectVal(map[string]cty.Value{
			"identity": str("azure"), "tenant_id": str("00000000-0000-0000-0000-000000000003"), "client_id": str("00000000-0000-0000-0000-000000000004"),
		}),
		"gcp": cty.ObjectVal(map[string]cty.Value{
			"identity": str(
				"azure",
			),
			"project":                    str("fake-test-project"),
			"workload_identity_provider": str("projects/0/locations/global/workloadIdentityPools/p/providers/azure-server"),
			"service_account":            cty.NullVal(cty.String),
			"audience":                   str("00000000-0000-0000-0000-000000000004"),
		}),
	})
	want := map[string][]string{
		"aws":   {"identity", "role_arn"},
		"azure": {"client_id", "identity", "tenant_id"},
		"gcp":   {"audience", "identity", "project", "workload_identity_provider"},
	}
	for _, root := range serverClouds {
		files := parseRoot(t, root)
		if _, ok := block(files, "variable", "cloud_identity"); !ok {
			t.Errorf("%s declares no cloud_identity", root)
			continue
		}
		ctx := &hcl.EvalContext{Variables: map[string]cty.Value{"var": cty.ObjectVal(map[string]cty.Value{"cloud_identity": identity})}}
		got, diags := local(t, files, root, "cloud").Value(ctx)
		if diags.HasErrors() {
			t.Errorf("%s: the cloud local: %v", root, diags)
			continue
		}
		sections := map[string][]string{}
		for name, section := range got.AsValueMap() {
			sections[name] = slices.Sorted(maps.Keys(section.AsValueMap()))
		}
		if !maps.EqualFunc(sections, want, slices.Equal) {
			t.Errorf("%s: the cloud local writes %v, want %v without its null fields", root, sections, want)
		}
		none, diags := local(t, files, root, "cloud").Value(&hcl.EvalContext{Variables: map[string]cty.Value{"var": cty.ObjectVal(map[string]cty.Value{
			"cloud_identity": cty.ObjectVal(map[string]cty.Value{"aws": cty.NullVal(identity.GetAttr("aws").Type()), "azure": identity.GetAttr("azure")}),
		})}})
		if diags.HasErrors() || !slices.Equal(slices.Sorted(maps.Keys(none.AsValueMap())), []string{"azure"}) {
			t.Errorf("%s: a null section is written: %v %v", root, none, diags)
		}
		// The server's configuration takes the cloud local; nothing in it
		// is a key or a client secret.
		references := false
		for _, traversal := range local(t, files, root, "config").Variables() {
			if traversal.RootName() == "local" && len(traversal) > 1 {
				if attr, ok := traversal[1].(hcl.TraverseAttr); ok && attr.Name == "cloud" {
					references = true
				}
			}
		}
		if !references {
			t.Errorf("%s: the config local does not take local.cloud", root)
		}
		v, _ := block(files, "variable", "cloud_identity")
		text := strings.ToLower(string(v.Body.Attributes["type"].SrcRange.SliceBytes(fileOf(files, v).raw)))
		for _, secret := range []string{"secret", "access_key", "password", "private_key"} {
			if strings.Contains(text, secret) {
				t.Errorf("%s: cloud_identity takes %s", root, secret)
			}
		}
	}
	for root, variable := range map[string]string{"aws": "task_role_name", "azure": "identity_id"} {
		if _, ok := block(parseRoot(t, root), "variable", variable); !ok {
			t.Errorf("%s declares no %s", root, variable)
		}
	}
}

// fileOf is the file that holds b.
func fileOf(files []rootFile, b *hclsyntax.Block) rootFile {
	for _, f := range files {
		if f.name == path.Base(b.Range().Filename) {
			return f
		}
	}
	return rootFile{}
}

func TestUnitEveryGitHubFederatedCredentialUsesTheRootsSubject(t *testing.T) {
	const root = "workers-identity/azure"
	files := parseRoot(t, root)
	credentials := 0
	for _, f := range files {
		for _, b := range f.body.Blocks {
			if b.Type != "resource" || len(b.Labels) != 2 ||
				(b.Labels[0] != "azurerm_federated_identity_credential" && b.Labels[0] != "azuread_application_federated_identity_credential") {
				continue
			}
			issuer, ok := b.Body.Attributes["issuer"]
			if !ok {
				t.Errorf("%s.%s names no issuer", b.Labels[0], b.Labels[1])
				continue
			}
			if v, d := issuer.Expr.Value(nil); d.HasErrors() || v.AsString() != "https://"+githubIssuer {
				continue
			}
			credentials++
			subject, ok := b.Body.Attributes["subject"]
			traversal, isTraversal := subject.Expr.(*hclsyntax.ScopeTraversalExpr)
			if !ok || !isTraversal || len(traversal.Traversal) != 2 || traversal.Traversal.RootName() != "var" ||
				traversal.Traversal[1].(hcl.TraverseAttr).Name != "subject" { //nolint:forcetypeassert // a var reference's second step is an attribute
				t.Errorf("%s.%s: GitHub's credential's subject is not var.subject", b.Labels[0], b.Labels[1])
			}
		}
	}
	// The CI identity's and the grant principal's.
	if credentials != 2 {
		t.Errorf("%s holds %d GitHub federated credentials, want 2", root, credentials)
	}
	v, ok := block(files, "variable", "subject")
	if !ok {
		t.Fatalf("%s declares no subject", root)
	}
	def := v.Body.Attributes["default"].SrcRange
	for _, f := range files {
		for i := 0; ; {
			at := bytes.Index(f.raw[i:], []byte(`"repo:`))
			if at < 0 {
				break
			}
			offset := i + at
			if f.name != path.Base(def.Filename) || offset < def.Start.Byte || offset >= def.End.Byte {
				t.Errorf("%s/%s holds a subject literal at byte %d, outside the subject variable's default", root, f.name, offset)
			}
			i = offset + 1
		}
	}
}

func TestUnitTheInputsSecretsStayManual(t *testing.T) {
	m := repositoryMapping(t)
	for _, cloud := range serverClouds {
		name := "WORKERS_" + strings.ToUpper(cloud) + "_INPUTS"
		r, err := m.Lookup("workers-identity/" + cloud)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(r.Manual, name) {
			t.Errorf("%s is not under workers-identity/%s's manual:", name, cloud)
		}
		for _, other := range m.Roots {
			if _, ok := other.Secrets[name]; ok {
				t.Errorf("%s writes %s, a secret the maintainer assembles", other.Name, name)
			}
		}
	}
}

// serverInputs are the fields of each cloud's serverIdentity and
// serverTrust, spelled as the inputs file takes them.
var serverInputs = map[string]map[string][]string{
	"aws": {
		"serverIdentity": {"roleArn", "roleName"},
		"serverTrust":    {"roleArns.azure", "roleArns.gcp", "webIdentityIssuer"},
	},
	"azure": {
		"serverIdentity": {"clientId", "id", "principalId"},
		"serverTrust":    {"operatorApplicationClientId", "tenantId"},
	},
	"gcp": {
		"serverIdentity": {"serviceAccount"},
		"serverTrust":    {"installationServiceAccount", "integrationProject", "project", "serverProviders.aws", "serverProviders.azure"},
	},
}

// The maintainer pastes server_inputs into the inputs secret unchanged,
// so it holds exactly the inputs file's two keys and their fields.
func TestUnitEachWorkersIdentityRootOutputsTheServerInputs(t *testing.T) {
	for _, cloud := range serverClouds {
		root := "workers-identity/" + cloud
		out, ok := block(parseRoot(t, root), "output", "server_inputs")
		if !ok {
			t.Errorf("%s has no server_inputs output", root)
			continue
		}
		object, ok := out.Body.Attributes["value"].Expr.(*hclsyntax.ObjectConsExpr)
		if !ok {
			t.Errorf("%s: server_inputs is not an object", root)
			continue
		}
		got := map[string][]string{}
		for key, value := range objectKeys(t, object) {
			inner, ok := value.(*hclsyntax.ObjectConsExpr)
			if !ok {
				t.Errorf("%s: server_inputs.%s is not an object", root, key)
				continue
			}
			got[key] = leaves(t, inner, "")
		}
		if !maps.EqualFunc(got, serverInputs[cloud], slices.Equal) {
			t.Errorf("%s: server_inputs holds %v, want %v", root, got, serverInputs[cloud])
		}
	}
}

// objectKeys are o's literal keys and their values.
func objectKeys(t *testing.T, o *hclsyntax.ObjectConsExpr) map[string]hclsyntax.Expression {
	t.Helper()
	out := map[string]hclsyntax.Expression{}
	for _, item := range o.Items {
		k, d := item.KeyExpr.Value(nil)
		if d.HasErrors() {
			t.Fatalf("%s: a key is not a literal", item.KeyExpr.Range())
		}
		out[k.AsString()] = item.ValueExpr
	}
	return out
}

// leaves are the dotted paths of o's values that are no object, sorted.
func leaves(t *testing.T, o *hclsyntax.ObjectConsExpr, prefix string) []string {
	t.Helper()
	var out []string
	for key, value := range objectKeys(t, o) {
		if inner, ok := value.(*hclsyntax.ObjectConsExpr); ok {
			out = append(out, leaves(t, inner, prefix+key+".")...)
			continue
		}
		out = append(out, prefix+key)
	}
	slices.Sort(out)
	return out
}
