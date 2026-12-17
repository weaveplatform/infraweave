package relyingparty_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/zclconf/go-cty/cty"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/relyingparty"
)

// party is a relying_parties output of one entry with the given name and
// principal, for roots that test the evaluator rather than a cloud.
func party(name, roleARN string) string {
	return `output "relying_parties" {
  value = [{
    cloud = "test", credential_issuing_path = "p", worker_pool_cloud = null, name = ` + name + `
    expect = "granted", grant = "direct", stack = null
    principal = { role_arn = ` + roleARN + `, region = "r", external_id = null }
    value = { locator = "l", sha256 = sha256("v") }
  }]
}
`
}

func root(files ...string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for i, f := range files {
		fsys[string(rune('a'+i))+".tf"] = &fstest.MapFile{Data: []byte(f)}
	}
	return fsys
}

func TestUnitLoadReadsTheTerraformFilesOfADirectory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	files := map[string]string{
		"main.tf":   `resource "test_role" "b" {}` + "\n" + `resource "test_role" "a" {}` + "\n" + `data "test_account" "this" {}`,
		"out.tf":    party(`"n"`, `test_role.a.arn`),
		"notes.txt": `resource "test_ignored" "x" {}`,
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r, err := relyingparty.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := r.Resources()
	if !slices.Equal(got["test_role"], []string{"a", "b"}) || !slices.Equal(got["data.test_account"], []string{"this"}) || len(got) != 2 {
		t.Errorf("Resources = %v", got)
	}
	e, err := r.Evaluate(nil)
	if err != nil {
		t.Fatal(err)
	}
	// sha256("v")
	const v = "4c94485e0c21ae6c41ce1dfe7b6bfaceea5ab68e40a2476f50208e526f506080"
	if len(e.RelyingParties) != 1 || e.RelyingParties[0].Principal.RoleARN != "${test_role.a.arn}" || e.RelyingParties[0].Value.SHA256 != v {
		t.Errorf("RelyingParties = %+v", e.RelyingParties)
	}
	if in := e.Instances("data.test_account"); len(in) != 1 || in[0].Address != "data.test_account.this" {
		t.Errorf("the data source's instances = %+v", in)
	}
}

func TestUnitLoadRefusesARootItCannotRead(t *testing.T) {
	t.Parallel()
	for name, fsys := range map[string]fstest.MapFS{
		"no .tf file":    {"README.md": &fstest.MapFile{Data: []byte("# root")}},
		"a syntax error": root(`resource "x" {`),
		"a bad pattern":  nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if fsys == nil {
				if _, err := relyingparty.Load(filepath.Join(t.TempDir(), "absent")); !errors.Is(err, relyingparty.ErrRoot) {
					t.Errorf("Load of an absent directory = %v", err)
				}
				return
			}
			if _, err := relyingparty.LoadFS(fsys); !errors.Is(err, relyingparty.ErrRoot) {
				t.Errorf("LoadFS = %v, want ErrRoot", err)
			}
		})
	}
	unreadable := fstest.MapFS{"a.tf": &fstest.MapFile{Mode: os.ModeDir}}
	if _, err := relyingparty.LoadFS(unreadable); !errors.Is(err, relyingparty.ErrRoot) {
		t.Errorf("LoadFS of a directory named a.tf = %v", err)
	}
}

func TestUnitEvaluateFollowsForEachAndEach(t *testing.T) {
	t.Parallel()
	r, err := relyingparty.LoadFS(root(`
variable "names" {
  type    = set(string)
  default = ["b", "a"]
}
locals {
  # roles reads base, which follows it.
  roles = { for k, v in local.base : k => v }
  base  = { for n in var.names : n => "role-${n}" }
}
resource "test_thing" "each" {
  for_each = var.names
  label    = each.value
}
resource "test_role" "r" {
  for_each   = local.roles
  name       = each.value
  thing      = test_thing.each[each.key].label_ref
  depends_on = [test_thing.each]
}
`, party(`keys(test_role.r)[0]`, `test_role.r["a"].arn`)))
	if err != nil {
		t.Fatal(err)
	}
	e, err := r.Evaluate(nil)
	if err != nil {
		t.Fatal(err)
	}
	things := e.Instances("test_thing")
	if len(things) != 2 || things[0].Key != "a" || things[0].Attributes["label"].AsString() != "a" || things[1].Address != `test_thing.each["b"]` {
		t.Errorf("test_thing = %+v", things)
	}
	roles := e.Instances("test_role")
	if len(roles) != 2 || roles[1].Attributes["name"].AsString() != "role-b" || roles[1].Attributes["thing"].AsString() != `${test_thing.each["b"].label_ref}` {
		t.Errorf("test_role = %+v", roles)
	}
	if _, ok := roles[0].Attributes["depends_on"]; ok {
		t.Error("a meta-argument is an attribute")
	}
	if rp := e.RelyingParties; len(rp) != 1 || rp[0].Name != "a" || rp[0].WorkerPoolCloud != "" || rp[0].Principal.ExternalID != "" {
		t.Errorf("RelyingParties = %+v", rp)
	}
}

func TestUnitEvaluateRefusesWhatTerraformWouldRefuse(t *testing.T) {
	t.Parallel()
	ok := party(`"n"`, `"arn"`)
	tests := []struct {
		name  string
		files []string
		in    map[string]cty.Value
		want  string
	}{
		{"a missing input", []string{`variable "x" {}`, ok}, nil, "var.x is required"},
		{"an undeclared input", []string{ok}, map[string]cty.Value{"y": cty.True}, "the input y names no variable"},
		{"an input of the wrong type", []string{`variable "x" { type = number }`, ok}, map[string]cty.Value{"x": cty.StringVal("one")}, "var.x"},
		{"an unknown type", []string{`variable "x" { type = strang }`, ok}, nil, "var.x"},
		{"a default that is not a literal", []string{`variable "x" { default = local.y }`, ok}, nil, "var.x's default"},
		{"a failed validation", []string{`variable "x" {
  default = "a"
  validation {
    condition     = var.x == "b"
    error_message = "x must be b."
  }
}`, ok}, nil, "var.x: x must be b."},
		{"a failed validation without a message", []string{`variable "x" {
  default = "a"
  validation { condition = var.x == "b" }
}`, ok}, nil, "var.x: the validation fails"},
		{"a validation without a condition", []string{`variable "x" {
  default = "a"
  validation { error_message = "m" }
}`, ok}, nil, "without a condition"},
		{"a validation that does not evaluate", []string{`variable "x" {
  default = "a"
  validation {
    condition     = var.y
    error_message = "m"
  }
}`, ok}, nil, "var.x's validation"},
		{"a local that does not evaluate", []string{`locals { a = nope(1) }`, ok}, nil, "local.a does not evaluate"},
		{"a for_each that does not evaluate", []string{`resource "t" "r" { for_each = var.absent }`, ok}, nil, "t.r's for_each does not evaluate"},
		{"a for_each of a list", []string{`resource "t" "r" { for_each = ["a"] }`, ok}, nil, "not a map or a set of strings"},
		{"a for_each of null", []string{`resource "t" "r" { for_each = null }`, ok}, nil, "it is null"},
		{"an attribute that does not evaluate", []string{`resource "t" "r" { a = var.absent }`, ok}, nil, "t.r.a"},
		{"an each attribute that does not evaluate", []string{`resource "t" "r" {
  for_each = { k = 1 }
  a        = each.value.absent
}`, ok}, nil, `t.r["k"].a`},
		{"an output without a value", []string{`output "o" {}`, ok}, nil, "output o has no value"},
		{"an output that does not evaluate", []string{`output "o" { value = var.absent }`, ok}, nil, "output o"},
		{"no relying_parties", []string{`output "o" { value = 1 }`}, nil, "no relying_parties output"},
		{"relying_parties that are no list", []string{`output "relying_parties" { value = { a = 1 } }`}, nil, "not a list"},
		{
			"an entry without an attribute",
			[]string{`output "relying_parties" { value = [{ cloud = "c" }] }`},
			nil,
			"relying_parties[0]: unusable value: it has no credential_issuing_path",
		},
		{"an entry that is no object", []string{`output "relying_parties" { value = ["c"] }`}, nil, "relying_parties[0]: unusable value: it has no cloud"},
		{"an entry whose attribute is no string", []string{strings.Replace(ok, `grant = "direct"`, `grant = 1`, 1)}, nil, "its grant is not a string"},
		{"an entry without a principal", []string{strings.Replace(ok, `principal = {`, `principals = {`, 1)}, nil, "it has no principal"},
		{"a principal that is no object", []string{strings.Replace(ok, `principal = {`, `principal = "p", x = {`, 1)}, nil, "its principal is not an object"},
		{"a principal of no attribute", []string{strings.Replace(ok, `role_arn = "arn", region = "r", external_id = null`, ``, 1)}, nil, "its principal is not an object"},
		{"a principal of an attribute no shape names", []string{strings.Replace(ok, `region = "r"`, `account = "r"`, 1)}, nil, "the attribute account"},
		{"a principal attribute that is no string", []string{strings.Replace(ok, `region = "r"`, `region = 1`, 1)}, nil, "its region is not a string"},
		{"a lookup of a missing key without a default", []string{`locals { a = lookup({ b = 1 }, "a") }`, ok}, nil, "local.a"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r, err := relyingparty.LoadFS(root(tt.files...))
			if err != nil {
				t.Fatal(err)
			}
			_, err = r.Evaluate(tt.in)
			if !errors.Is(err, relyingparty.ErrRoot) || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Evaluate = %v, want ErrRoot naming %q", err, tt.want)
			}
		})
	}
}

func TestUnitEvaluateLooksUpAsTerraformDoes(t *testing.T) {
	t.Parallel()
	r, err := relyingparty.LoadFS(root(`
output "o" {
  value = [
    lookup({ a = "x" }, "a", null),
    lookup({ a = "x" }, "b", "d"),
    lookup(tomap({ a = "x" }), "a"),
    lookup({ a = "x" }, "b", null) == null,
  ]
}
`, party(`"n"`, `"arn"`)))
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.Evaluate(nil)
	if err == nil || !strings.Contains(err.Error(), "tomap") {
		t.Fatalf("a function the roots do not call: %v", err)
	}
	r, err = relyingparty.LoadFS(root(`
variable "m" {
  type    = map(string)
  default = { a = "x" }
}
output "o" {
  value = [
    lookup({ a = "x" }, "a", null),
    lookup({ a = "x" }, "b", "d"),
    lookup(var.m, "a"),
    lookup({ a = "x" }, "b", null) == null,
  ]
}
`, party(`"n"`, `"arn"`)))
	if err != nil {
		t.Fatal(err)
	}
	e, err := r.Evaluate(nil)
	if err != nil {
		t.Fatal(err)
	}
	want := cty.TupleVal([]cty.Value{cty.StringVal("x"), cty.StringVal("d"), cty.StringVal("x"), cty.True})
	if got := e.Outputs["o"]; !got.RawEquals(want) {
		t.Errorf("o = %#v, want %#v", got, want)
	}
}

func TestUnitEvaluateMeasuresLengthAsTerraformDoes(t *testing.T) {
	t.Parallel()
	r, err := relyingparty.LoadFS(root(`
output "o" {
  value = [length("héllo"), length(["a", "b"]), length({ a = 1 }), substr("abcdef", 1, 3)]
}
`, party(`"n"`, `"arn"`)))
	if err != nil {
		t.Fatal(err)
	}
	e, err := r.Evaluate(nil)
	if err != nil {
		t.Fatal(err)
	}
	want := cty.TupleVal([]cty.Value{cty.NumberIntVal(5), cty.NumberIntVal(2), cty.NumberIntVal(1), cty.StringVal("bcd")})
	if got := e.Outputs["o"]; !got.RawEquals(want) {
		t.Errorf("o = %#v, want %#v", got, want)
	}
	r, err = relyingparty.LoadFS(root(`locals { n = length(1) }`, party(`"n"`, `"arn"`)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Evaluate(nil); !errors.Is(err, relyingparty.ErrRoot) || !strings.Contains(err.Error(), "local.n") {
		t.Errorf("the length of a number = %v, want ErrRoot naming local.n", err)
	}
}

func TestUnitEvaluateReplacesAndConvertsAsTerraformDoes(t *testing.T) {
	t.Parallel()
	r, err := relyingparty.LoadFS(root(`
output "o" {
  value = [
    replace(lower("IO.Infraweave.Run"), "/[^a-z0-9_-]/", "_"),
    replace("a.b.c", ".", "-"),
    replace("/", "/", "x"),
    replace("aXbXc", "/(X)/", "<$1>"),
    length(toset(["a", "b", "a"])),
  ]
}
`, party(`"n"`, `"arn"`)))
	if err != nil {
		t.Fatal(err)
	}
	e, err := r.Evaluate(nil)
	if err != nil {
		t.Fatal(err)
	}
	want := cty.TupleVal([]cty.Value{
		cty.StringVal("io_infraweave_run"), cty.StringVal("a-b-c"), cty.StringVal("x"), cty.StringVal("a<X>b<X>c"), cty.NumberIntVal(2),
	})
	if got := e.Outputs["o"]; !got.RawEquals(want) {
		t.Errorf("o = %#v, want %#v", got, want)
	}
	r, err = relyingparty.LoadFS(root(`locals { bad = replace("a", "/(/", "b") }`, party(`"n"`, `"arn"`)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Evaluate(nil); !errors.Is(err, relyingparty.ErrRoot) || !strings.Contains(err.Error(), "local.bad") {
		t.Errorf("a replace of a bad pattern = %v, want ErrRoot naming local.bad", err)
	}
}

func TestUnitEvaluateAnswersTheNestedBlocksOfAnInstance(t *testing.T) {
	t.Parallel()
	r, err := relyingparty.LoadFS(root(`
resource "test_provider" "p" {
  for_each = { a = "https://a.test" }
  name     = each.key
  oidc {
    issuer_uri        = each.value
    allowed_audiences = [each.key]
  }
  oidc {
    issuer_uri = "second"
  }
  lifecycle {
    ignore_changes = [name]
  }
}
`, party(`"n"`, `"arn"`)))
	if err != nil {
		t.Fatal(err)
	}
	e, err := r.Evaluate(nil)
	if err != nil {
		t.Fatal(err)
	}
	in := e.Instances("test_provider")[0]
	oidc := in.Blocks["oidc"]
	if len(oidc) != 2 || oidc[0]["issuer_uri"].AsString() != "https://a.test" || oidc[1]["issuer_uri"].AsString() != "second" ||
		!oidc[0]["allowed_audiences"].RawEquals(cty.TupleVal([]cty.Value{cty.StringVal("a")})) {
		t.Errorf("the oidc blocks = %#v", oidc)
	}
	if _, ok := in.Blocks["lifecycle"]; ok || len(in.Blocks) != 1 {
		t.Errorf("the blocks = %v, want only oidc", in.Blocks)
	}
	r, err = relyingparty.LoadFS(root(`resource "t" "r" {
  oidc {
    issuer_uri = var.absent
  }
}`, party(`"n"`, `"arn"`)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Evaluate(nil); !errors.Is(err, relyingparty.ErrRoot) || !strings.Contains(err.Error(), "t.r.oidc.issuer_uri") {
		t.Errorf("a nested attribute that does not evaluate = %v, want ErrRoot naming t.r.oidc.issuer_uri", err)
	}
}

func TestUnitEvaluateReadsAGCPPrincipal(t *testing.T) {
	t.Parallel()
	gcp := strings.Replace(party(`"n"`, `"arn"`), `principal = { role_arn = "arn", region = "r", external_id = null }`,
		`principal = { workload_identity_provider = "p", service_account = "s", audience = "a", project = "j", bucket = "b" }`, 1)
	r, err := relyingparty.LoadFS(root(gcp))
	if err != nil {
		t.Fatal(err)
	}
	e, err := r.Evaluate(nil)
	if err != nil {
		t.Fatal(err)
	}
	want := relyingparty.Principal{
		WorkloadIdentityProvider: "p", ServiceAccount: "s", Audience: "a", Project: "j", Bucket: "b",
		Attributes: []string{"audience", "bucket", "project", "service_account", "workload_identity_provider"},
	}
	if got := e.RelyingParties[0].Principal; !slices.Equal(got.Attributes, want.Attributes) || got.WorkloadIdentityProvider != "p" ||
		got.ServiceAccount != "s" || got.Audience != "a" || got.Project != "j" || got.Bucket != "b" {
		t.Errorf("the principal = %+v, want %+v", got, want)
	}
}
