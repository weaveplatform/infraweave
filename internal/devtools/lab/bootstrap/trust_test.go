package bootstrap_test

import (
	"fmt"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/function"
	"github.com/zclconf/go-cty/cty/function/stdlib"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/bootstrap"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// trustRefs is which refs of the workflow a root's GitHub trust admits.
type trustRefs int

const (
	// subjectOnly is AWS's and Azure's trust: the token subject names the
	// environment and no ref, so the environment's deployment branch rule
	// alone decides which branches may sign in. A row of no environment
	// is a job that waits on none, whose subject names main instead.
	subjectOnly trustRefs = iota
	// mainAndCloudRun admits the workflow on main or on a branch under
	// cloud-run/.
	mainAndCloudRun
	// mainOnly admits the workflow on main alone.
	mainOnly
	// noWorkflowRef admits a job in the environment whatever its workflow
	// and ref, leaving the branches to the environment's rule.
	noWorkflowRef
)

// cloudTrust is every root under test/terraform/cloud that trusts GitHub's
// OIDC issuer, the environment its trust admits, empty for a job of no
// environment, and the refs it admits.
// A root that trusts the issuer and has no row fails the check, so a new
// trust states its expectation here.
var cloudTrust = []trustRow{
	{"objectstore/aws", "object-storage-drivers", subjectOnly},
	{"objectstore/azure", "object-storage-drivers", subjectOnly},
	{"objectstore/gcp", "object-storage-drivers", mainAndCloudRun},
	{"kek/aws", "key-encryption-keys", subjectOnly},
	{"kek/azure", "key-encryption-keys", subjectOnly},
	{"kek/gcp", "key-encryption-keys", noWorkflowRef},
	{"workers-identity/aws", "managed-cloud-platform", subjectOnly},
	{"workers-identity/azure", "managed-cloud-platform", subjectOnly},
	{"workers-identity/gcp", "managed-cloud-platform", mainAndCloudRun},
	{"reaper-identity/azure", "", subjectOnly},
	{"reaper-identity/gcp", "", mainOnly},
	{"reaper-identity/aws", "", subjectOnly},
}

type trustRow struct {
	root, environment string
	refs              trustRefs
}

const githubIssuer = "token.actions.githubusercontent.com"

// workflowRefMember is a principalSet keyed on one exact workflow_ref,
// which a token from any other ref never equals.
var workflowRefMember = regexp.MustCompile(`principalSet://[^"]*/attribute\.workflow_ref/`)

// trustSource is a root's .tf files: their text, joined, their variables'
// defaults, their GitHub workload identity providers' evaluated
// conditions, and how many of the text's StringLike are an IAM condition
// block's test on a literal key outside GitHub's token, such as s3:prefix.
type trustSource struct {
	text            string
	variables       map[string]cty.Value
	conditions      []string
	otherStringLike int
}

// readTrust parses files, a root's .tf sources keyed by name, and
// evaluates its locals and every attribute_condition from the variables'
// defaults; a local that needs anything else is left out.
func readTrust(files map[string][]byte) (trustSource, error) {
	var bodies []*hclsyntax.Body
	otherStringLike := 0
	var text strings.Builder
	for _, name := range slices.Sorted(maps.Keys(files)) {
		file, diags := hclsyntax.ParseConfig(files[name], name, hcl.InitialPos)
		if diags.HasErrors() {
			return trustSource{}, diags
		}
		bodies = append(bodies, file.Body.(*hclsyntax.Body))                 //nolint:forcetypeassert // hclsyntax always parses to its own body
		otherStringLike += countOtherStringLike(file.Body.(*hclsyntax.Body)) //nolint:forcetypeassert // as above
		text.Write(files[name])
		text.WriteByte('\n')
	}
	src := trustSource{text: text.String(), variables: map[string]cty.Value{}, otherStringLike: otherStringLike}
	var locals []*hclsyntax.Attribute
	var conditions []*hclsyntax.Attribute
	for _, body := range bodies {
		for _, b := range body.Blocks {
			switch {
			case b.Type == "variable" && len(b.Labels) == 1:
				if a, ok := b.Body.Attributes["default"]; ok {
					if v, d := a.Expr.Value(nil); !d.HasErrors() {
						src.variables[b.Labels[0]] = v
					}
				}
			case b.Type == "locals":
				for _, a := range b.Body.Attributes {
					locals = append(locals, a)
				}
			case b.Type == "resource" && len(b.Labels) == 2 && b.Labels[0] == "google_iam_workload_identity_pool_provider" && trustsGitHub(b.Body):
				if a, ok := b.Body.Attributes["attribute_condition"]; ok {
					conditions = append(conditions, a)
				}
			}
		}
	}
	ctx := &hcl.EvalContext{
		Variables: map[string]cty.Value{"var": cty.ObjectVal(src.variables)},
		Functions: map[string]function.Function{"join": stdlib.JoinFunc},
	}
	known := map[string]cty.Value{}
	for progress := true; progress; {
		progress = false
		ctx.Variables["local"] = cty.ObjectVal(known)
		for _, a := range locals {
			if _, done := known[a.Name]; done {
				continue
			}
			if v, d := a.Expr.Value(ctx); !d.HasErrors() && v.IsWhollyKnown() {
				known[a.Name] = v
				progress = true
			}
		}
	}
	ctx.Variables["local"] = cty.ObjectVal(known)
	for _, a := range conditions {
		v, d := a.Expr.Value(ctx)
		if d.HasErrors() {
			return trustSource{}, d
		}
		if v.Type() != cty.String {
			return trustSource{}, fmt.Errorf("%s: attribute_condition is not a string", a.SrcRange)
		}
		src.conditions = append(src.conditions, v.AsString())
	}
	return src, nil
}

// trustsGitHub is whether a workload identity provider's oidc block names
// GitHub's issuer as a literal. A provider of another issuer, such as one
// that admits a hosted server's identity, holds no GitHub condition.
func trustsGitHub(provider *hclsyntax.Body) bool {
	for _, b := range provider.Blocks {
		if b.Type != "oidc" {
			continue
		}
		if a, ok := b.Body.Attributes["issuer_uri"]; ok {
			v, d := a.Expr.Value(nil)
			return !d.HasErrors() && v.Type() == cty.String && v.AsString() == "https://"+githubIssuer
		}
	}
	return false
}

func (s trustSource) stringVariable(name string) (string, bool) {
	v, ok := s.variables[name]
	if !ok || v.IsNull() || v.Type() != cty.String {
		return "", false
	}
	return v.AsString(), true
}

// conditionClauses is the condition a provider must hold for row, one
// clause per && operand, from the root's repository, repository_id and
// workflow defaults.
func (s trustSource) conditionClauses(row trustRow) ([]string, error) {
	repositoryID, ok := s.stringVariable("repository_id")
	if !ok {
		return nil, fmt.Errorf("%s has no repository_id default", row.root)
	}
	want := []string{"assertion.repository_id == '" + repositoryID + "'"}
	if row.environment != "" {
		want = append(want, "assertion.environment == '"+row.environment+"'")
	}
	if row.refs == noWorkflowRef {
		return want, nil
	}
	repository, okRepository := s.stringVariable("repository")
	workflow, okWorkflow := s.stringVariable("workflow")
	if !okRepository || !okWorkflow {
		return nil, fmt.Errorf("%s has no repository or workflow default", row.root)
	}
	refs := repository + "/" + workflow + "@refs/heads/"
	if row.refs == mainOnly {
		return append(want, "assertion.workflow_ref == '"+refs+"main'"), nil
	}
	return append(want, "(assertion.workflow_ref == '"+refs+"main' || "+
		"assertion.workflow_ref.startsWith('"+refs+"cloud-run/'))"), nil
}

// trustProblems is what in src disagrees with row; env is the environment
// bootstrap.yaml gives the root.
func trustProblems(row trustRow, env string, src trustSource) []string {
	var problems []string
	add := func(format string, a ...any) { problems = append(problems, row.root+": "+fmt.Sprintf(format, a...)) }
	if env != row.environment {
		add("%s gives it environment %q, want %q", bootstrap.MappingFile, env, row.environment)
	}
	// A job of no environment has the ref in its subject in place of the
	// environment; the only such trust admits main.
	context := ":environment:" + row.environment
	if row.environment == "" {
		context = ":ref:refs/heads/main"
	}
	subject, hasSubject := src.stringVariable("subject")
	switch {
	case hasSubject && (!strings.HasPrefix(subject, "repo:") || !strings.HasSuffix(subject, context)):
		add("subject default %q is not repo:…%s", subject, context)
	case hasSubject && strings.ContainsAny(subject, "*?"):
		add("subject default %q holds a wildcard", subject)
	case !hasSubject && row.refs == subjectOnly:
		add("its trust is by subject and it has no subject default")
	}
	if strings.Count(src.text, "StringLike") > src.otherStringLike {
		add("a trust condition compares with StringLike, which admits wildcards")
	}
	// The provider's condition limits the ref; a member keyed on one exact
	// workflow_ref refuses every other ref the condition admits.
	if workflowRefMember.MatchString(src.text) {
		add("a principalSet member is keyed on attribute.workflow_ref; the provider's condition limits the ref")
	}
	if strings.HasSuffix(row.root, "/gcp") {
		problems = append(problems, conditionProblems(row, src)...)
	} else if len(src.conditions) > 0 {
		add("a workload identity provider in a %s root", path.Base(row.root))
	}
	return problems
}

func conditionProblems(row trustRow, src trustSource) []string {
	want, err := src.conditionClauses(row)
	if err != nil {
		return []string{err.Error()}
	}
	if len(src.conditions) != 1 {
		return []string{fmt.Sprintf("%s: %d workload identity provider conditions, want 1", row.root, len(src.conditions))}
	}
	got := strings.Split(src.conditions[0], " && ")
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		return []string{fmt.Sprintf("%s: attribute_condition clauses\n  %q\nwant\n  %q", row.root, got, want)}
	}
	return nil
}

// trustedRoots are the roots under test/terraform/cloud whose .tf text
// names GitHub's OIDC issuer, with their .tf files.
func trustedRoots(t *testing.T) map[string]map[string][]byte {
	t.Helper()
	files := map[string]map[string][]byte{}
	err := repofiles.Walk(t, bootstrap.RootsDirectory, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}
			return nil
		}
		if path.Ext(p) != ".tf" {
			return nil
		}
		raw, err := repofiles.Read(t, p)
		if err != nil {
			return err
		}
		root := strings.TrimPrefix(path.Dir(p), bootstrap.RootsDirectory+"/")
		if files[root] == nil {
			files[root] = map[string][]byte{}
		}
		files[root][path.Base(p)] = raw
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	trusted := map[string]map[string][]byte{}
	for root, tf := range files {
		for _, raw := range tf {
			if strings.Contains(string(raw), githubIssuer) {
				trusted[root] = tf
			}
		}
	}
	return trusted
}

func TestUnitCloudTrustMatchesEachRootsExpectation(t *testing.T) {
	m := repositoryMapping(t)
	roots := trustedRoots(t)
	for root := range roots {
		if !slices.ContainsFunc(cloudTrust, func(r trustRow) bool { return r.root == root }) {
			t.Errorf("%s trusts %s and has no row in cloudTrust", root, githubIssuer)
		}
	}
	for _, row := range cloudTrust {
		files, ok := roots[row.root]
		if !ok {
			t.Errorf("%s has a row but does not trust %s", row.root, githubIssuer)
			continue
		}
		r, err := m.Lookup(row.root)
		if err != nil {
			t.Error(err)
			continue
		}
		src, err := readTrust(files)
		if err != nil {
			t.Errorf("%s: %v", row.root, err)
			continue
		}
		for _, p := range trustProblems(row, r.Environment, src) {
			t.Error(p)
		}
	}
}

// trustFixture is a Google Cloud root that admits main and cloud-run/
// branches in the environment e, which each subtest of
// TestUnitCloudTrustCheckRefusesABroaderTrust breaks one way.
const trustFixture = `
variable "repository" { default = "o/r" }
variable "repository_id" { default = "1" }
variable "workflow" { default = ".github/workflows/w.yml" }
variable "environment" { default = "e" }
variable "subject" { default = "repo:o/r:environment:e" }
locals {
  workflow_on_main         = "${var.repository}/${var.workflow}@refs/heads/main"
  workflow_on_run_branches = "${var.repository}/${var.workflow}@refs/heads/cloud-run/"
  pool                     = google_iam_workload_identity_pool.github.name
}
resource "google_iam_workload_identity_pool_provider" "github" {
  attribute_condition = join(" && ", [
    "assertion.repository_id == '${var.repository_id}'",
    "assertion.environment == '${var.environment}'",
    "(assertion.workflow_ref == '${local.workflow_on_main}' || assertion.workflow_ref.startsWith('${local.workflow_on_run_branches}'))",
  ])
  oidc { issuer_uri = "https://token.actions.githubusercontent.com" }
}
resource "google_service_account_iam_member" "federation" {
  member = "principalSet://iam.googleapis.com/${local.pool}/attribute.environment/${var.environment}"
}
`

func TestUnitCloudTrustCheckRefusesABroaderTrust(t *testing.T) {
	row := trustRow{"fixture/gcp", "e", mainAndCloudRun}
	check := func(src string) []string {
		t.Helper()
		parsed, err := readTrust(map[string][]byte{"main.tf": []byte(src)})
		if err != nil {
			t.Fatal(err)
		}
		return trustProblems(row, "e", parsed)
	}
	if got := check(trustFixture); len(got) != 0 {
		t.Fatalf("the fixture itself fails: %q", got)
	}
	for _, c := range []struct{ name, from, to, want string }{
		{"any branch", "@refs/heads/cloud-run/", "@refs/heads/", "clauses"},
		{"cloud-runaway", "@refs/heads/cloud-run/\"", "@refs/heads/cloud-run\"", "clauses"},
		{"any environment", "    \"assertion.environment == '${var.environment}'\",\n", "", "clauses"},
		{"any ref", "(assertion.workflow_ref == '${local.workflow_on_main}' || ", "(true || ", "clauses"},
		{"one exact ref", "attribute.environment/${var.environment}", "attribute.workflow_ref/${local.workflow_on_main}", "attribute.workflow_ref"},
		{"a ref subject", "repo:o/r:environment:e", "repo:o/r:ref:refs/heads/main", "is not repo:…:environment:e"},
		{"a wildcard subject", "repo:o/r:environment:e", "repo:o/*:environment:e", "holds a wildcard"},
		{"a StringLike condition", "locals {", "# StringLike\nlocals {", "StringLike"},
		{"a StringLike claim condition", "locals {", stringLikePolicy("token.actions.githubusercontent.com:sub") + "locals {", "StringLike"},
		{"a StringLike beside an admitted one", "locals {", stringLikePolicy("s3:prefix") + "# StringLike\nlocals {", "StringLike"},
		{"a StringLike principal in a trust", "locals {", stringLikeTrust + "locals {", "StringLike"},
	} {
		src := strings.Replace(trustFixture, c.from, c.to, 1)
		if src == trustFixture {
			t.Fatalf("%s: the edit changes nothing", c.name)
		}
		if got := check(src); !strings.Contains(strings.Join(got, "\n"), c.want) {
			t.Errorf("%s: problems %q, want one naming %q", c.name, got, c.want)
		}
	}
	if got := check(strings.Replace(trustFixture, "locals {", stringLikePolicy("s3:prefix")+"locals {", 1)); len(got) != 0 {
		t.Errorf("a StringLike condition on s3:prefix, outside the trust: %q", got)
	}
	if got := trustProblems(row, "other", trustSource{}); len(got) < 2 {
		t.Errorf("a root bootstrap.yaml gives another environment, without a subject or condition: %q", got)
	}
}

func TestUnitCloudTrustCheckRefusesAMainOnlyTrustThatAdmitsMore(t *testing.T) {
	row := trustRow{"fixture/gcp", "e", mainOnly}
	check := func(src string) []string {
		t.Helper()
		parsed, err := readTrust(map[string][]byte{"main.tf": []byte(src)})
		if err != nil {
			t.Fatal(err)
		}
		return trustProblems(row, "e", parsed)
	}
	const both = "(assertion.workflow_ref == '${local.workflow_on_main}' || assertion.workflow_ref.startsWith('${local.workflow_on_run_branches}'))"
	mainOnlyFixture := strings.Replace(trustFixture, both, "assertion.workflow_ref == '${local.workflow_on_main}'", 1)
	if got := check(mainOnlyFixture); len(got) != 0 {
		t.Fatalf("the main-only fixture itself fails: %q", got)
	}
	for _, c := range []struct{ name, src, want string }{
		{"cloud-run branches", trustFixture, "clauses"},
		{"no ref", strings.Replace(mainOnlyFixture, "    \"assertion.workflow_ref == '${local.workflow_on_main}'\",\n", "", 1), "clauses"},
		{"one exact ref", strings.Replace(mainOnlyFixture, "attribute.environment/${var.environment}", "attribute.workflow_ref/${local.workflow_on_main}", 1), "attribute.workflow_ref"},
	} {
		if c.src == mainOnlyFixture {
			t.Fatalf("%s: the edit changes nothing", c.name)
		}
		if got := check(c.src); !strings.Contains(strings.Join(got, "\n"), c.want) {
			t.Errorf("%s: problems %q, want one naming %q", c.name, got, c.want)
		}
	}
}

// A trust of a job that waits on no environment holds no environment
// clause, and its subject names main.
func TestUnitCloudTrustCheckRefusesANoEnvironmentTrustThatAdmitsMore(t *testing.T) {
	row := trustRow{"fixture/gcp", "", mainOnly}
	check := func(src string) []string {
		t.Helper()
		parsed, err := readTrust(map[string][]byte{"main.tf": []byte(src)})
		if err != nil {
			t.Fatal(err)
		}
		return trustProblems(row, "", parsed)
	}
	const both = "(assertion.workflow_ref == '${local.workflow_on_main}' || assertion.workflow_ref.startsWith('${local.workflow_on_run_branches}'))"
	fixture := strings.Replace(trustFixture, both, "assertion.workflow_ref == '${local.workflow_on_main}'", 1)
	fixture = strings.Replace(fixture, "    \"assertion.environment == '${var.environment}'\",\n", "", 1)
	fixture = strings.Replace(fixture, "repo:o/r:environment:e", "repo:o/r:ref:refs/heads/main", 1)
	fixture = strings.Replace(fixture, "attribute.environment/${var.environment}", "attribute.repository_id/${var.repository_id}", 1)
	if got := check(fixture); len(got) != 0 {
		t.Fatalf("the no-environment fixture itself fails: %q", got)
	}
	for _, c := range []struct{ name, src, want string }{
		{"no ref", strings.Replace(fixture, "    \"assertion.workflow_ref == '${local.workflow_on_main}'\",\n", "", 1), "clauses"},
		{"an environment clause", strings.Replace(fixture, "  attribute_condition = join(\" && \", [\n",
			"  attribute_condition = join(\" && \", [\n    \"assertion.environment == '${var.environment}'\",\n", 1), "clauses"},
		{"an environment subject", strings.Replace(fixture, "repo:o/r:ref:refs/heads/main", "repo:o/r:environment:e", 1), "is not repo:…:ref:refs/heads/main"},
		{"another branch", strings.Replace(fixture, "repo:o/r:ref:refs/heads/main", "repo:o/r:ref:refs/heads/other", 1), "is not repo:…:ref:refs/heads/main"},
	} {
		if c.src == fixture {
			t.Fatalf("%s: the edit changes nothing", c.name)
		}
		if got := check(c.src); !strings.Contains(strings.Join(got, "\n"), c.want) {
			t.Errorf("%s: problems %q, want one naming %q", c.name, got, c.want)
		}
	}
}

// countOtherStringLike counts the condition blocks in body, at any depth,
// whose test is the literal StringLike, or StringLike under a set
// operator such as ForAllValues:StringLike, whose variable is a literal key
// that is not one of GitHub's token claims, and that no block with a
// principals block encloses. Every trust document names principals and no
// identity policy does, so only an identity policy's StringLike, such as
// one on s3:prefix or on a web identity token's audience, is exempt.
// Every other StringLike in a trusted root's text, in a trust statement
// on any key, a jsonencode'd policy, a comment or a claim's condition,
// stays counted against it.
func countOtherStringLike(body *hclsyntax.Body) int {
	return countStringLikeIn(body, false)
}

func countStringLikeIn(body *hclsyntax.Body, inTrust bool) int {
	inTrust = inTrust || namesPrincipals(body)
	n := 0
	for _, b := range body.Blocks {
		if test := literal(b.Body.Attributes["test"]); !inTrust && b.Type == "condition" && (test == "StringLike" || strings.HasSuffix(test, ":StringLike")) {
			if v := literal(b.Body.Attributes["variable"]); v != "" && !strings.Contains(v, githubIssuer) {
				n++
			}
		}
		n += countStringLikeIn(b.Body, inTrust)
	}
	return n
}

// namesPrincipals reports whether body holds a principals block, written
// out or as a dynamic block.
func namesPrincipals(body *hclsyntax.Body) bool {
	for _, b := range body.Blocks {
		if b.Type == "principals" || b.Type == "not_principals" ||
			(b.Type == "dynamic" && len(b.Labels) == 1 && (b.Labels[0] == "principals" || b.Labels[0] == "not_principals")) {
			return true
		}
	}
	return false
}

// literal is a's value when it is a literal string, and empty otherwise.
func literal(a *hclsyntax.Attribute) string {
	if a == nil {
		return ""
	}
	v, d := a.Expr.Value(nil)
	if d.HasErrors() || v.IsNull() || v.Type() != cty.String {
		return ""
	}
	return v.AsString()
}

// stringLikePolicy is a policy document whose one condition compares key
// with StringLike.
func stringLikePolicy(key string) string {
	return `data "aws_iam_policy_document" "p" {
  statement {
    condition {
      test     = "StringLike"
      variable = "` + key + `"
      values   = ["runs/*"]
    }
  }
}
`
}

// stringLikeTrust is a trust statement that admits any role of any account
// through a StringLike on aws:PrincipalArn, a key outside GitHub's claims.
const stringLikeTrust = `data "aws_iam_policy_document" "t" {
  statement {
    actions = ["sts:AssumeRole"]
    principals {
      type        = "AWS"
      identifiers = ["*"]
    }
    condition {
      test     = "StringLike"
      variable = "aws:PrincipalArn"
      values   = ["arn:aws:iam::*:role/*"]
    }
  }
}
`
