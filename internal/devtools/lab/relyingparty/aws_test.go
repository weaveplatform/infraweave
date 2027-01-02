package relyingparty_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/zclconf/go-cty/cty"
	ctyjson "github.com/zclconf/go-cty/cty/json"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/aws"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/relyingparty"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

const (
	awsRoot   = "test/terraform/cloud/credential-federation/aws"
	awsInputs = "internal/devtools/lab/relyingparty/testdata/aws.inputs.json"
	ciGrant   = "test/terraform/cloud/workers-identity/aws/federation.tf"
	reaperTF  = "test/terraform/cloud/reaper-identity/aws/main.tf"
)

// The credential issuing paths, as GLOSSARY.md names them.
const (
	tokenPath  = "infraweave-issued-oidc-token"
	serverPath = "server-assumed-cloud-role"
	workerPath = "worker-assumed-cloud-role"
)

// provider is the reference the OIDC provider's ARN evaluates to.
const oidcProvider = "${aws_iam_openid_connect_provider.deployment.arn}"

// integration is a ULID an integration could have; the trusts never name
// one.
const integration = "01JFEDERATIONAWS0000000000"

// loadAWS reads the aws relying-party root.
func loadAWS(t *testing.T) relyingparty.Root {
	t.Helper()
	r, err := relyingparty.LoadFS(repofiles.FS(t, awsRoot))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// inputs are the aws example inputs, each edit applied to their JSON form.
func inputs(t *testing.T, edits ...func(map[string]any)) map[string]cty.Value {
	t.Helper()
	return inputsOf(t, awsInputs, edits...)
}

// inputsOf are the example inputs of the file path, each edit applied to
// their JSON form.
func inputsOf(t *testing.T, path string, edits ...func(map[string]any)) map[string]cty.Value {
	t.Helper()
	raw, err := repofiles.Read(t, path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	for _, edit := range edits {
		edit(doc)
	}
	out := map[string]cty.Value{}
	for name, v := range doc {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		ty, err := ctyjson.ImpliedType(b)
		if err != nil {
			t.Fatal(err)
		}
		if out[name], err = ctyjson.Unmarshal(b, ty); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// example is the example inputs as Go values, for the requests a run makes.
type example struct {
	owner, issuerKey, audience, slug, space, server string
	workers                                         map[string]string
	iamPath, boundary                               string
}

func exampleOf(t *testing.T) example {
	t.Helper()
	in := inputs(t)
	s := func(v cty.Value, path ...string) string {
		for _, name := range path {
			v = v.GetAttr(name)
		}
		return v.AsString()
	}
	workers := map[string]string{}
	for cloud, arn := range in["worker_principal_arns"].AsValueMap() {
		workers[cloud] = arn.AsString()
	}
	return example{
		owner: s(in["ownership"], "owner"), issuerKey: strings.TrimPrefix(s(in["issuer"]), "https://"), audience: s(in["audience"]),
		slug: s(in["account_slug"]), space: s(in["space_id"]), server: s(in["server_principal_arn"]), workers: workers,
		iamPath: s(in["role_scope"], "iam_path"), boundary: s(in["role_scope"], "permissions_boundary"),
	}
}

func evaluate(t *testing.T, r relyingparty.Root, in map[string]cty.Value) relyingparty.Evaluation {
	t.Helper()
	e, err := r.Evaluate(in)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// instance is the instance of typ whose key is key.
func instance(t *testing.T, e relyingparty.Evaluation, typ, key string) relyingparty.Instance {
	t.Helper()
	for _, in := range e.Instances(typ) {
		if in.Key == key {
			return in
		}
	}
	t.Fatalf("no %s instance %q", typ, key)
	return relyingparty.Instance{}
}

func str(t *testing.T, in relyingparty.Instance, attr string) string {
	t.Helper()
	v, ok := in.Attributes[attr]
	if !ok || v.IsNull() || v.Type() != cty.String {
		t.Fatalf("%s.%s is not a string: %#v", in.Address, attr, v)
	}
	return v.AsString()
}

// ref is the reference a computed attribute evaluates to.
func ref(typ, name, key, attr string) string {
	return fmt.Sprintf("${%s.%s[%q].%s}", typ, name, key, attr)
}

// document is an IAM policy document as the roots write it.
//
//nolint:tagliatelle // IAM's policy grammar spells its elements so
type document struct {
	Version   string      `json:"Version"`
	Statement []statement `json:"Statement"`
}

//nolint:tagliatelle // IAM's policy grammar spells its elements so
type statement struct {
	Effect    string                         `json:"Effect"`
	Action    strings_                       `json:"Action"`
	Principal map[string]strings_            `json:"Principal"`
	Resource  strings_                       `json:"Resource"`
	Condition map[string]map[string]strings_ `json:"Condition"`
}

// strings_ is a policy element that is one string or a list of them.
type strings_ []string

func (s *strings_) UnmarshalJSON(b []byte) error {
	var one string
	if json.Unmarshal(b, &one) == nil {
		*s = strings_{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return fmt.Errorf("a policy element: %w", err)
	}
	*s = many
	return nil
}

func policy(t *testing.T, in relyingparty.Instance, attr string) document {
	t.Helper()
	var d document
	if err := json.Unmarshal([]byte(str(t, in, attr)), &d); err != nil {
		t.Fatalf("%s.%s: %v", in.Address, attr, err)
	}
	if d.Version != "2012-10-17" {
		t.Errorf("%s.%s's Version = %q", in.Address, attr, d.Version)
	}
	return d
}

// request is an STS call: the action, the caller's principal by type and
// the condition keys the call carries.
type request struct {
	action, principalType, principal string
	context                          map[string]string
}

// admits reports whether trust allows r: a statement whose action,
// principal and every condition match. A principal of the account root
// stands for every principal of that account, whose own policy must then
// allow the call too. A deny or a condition operator these roots do not
// use fails the test, so a new one is read before it is trusted.
func admits(t *testing.T, trust document, r request) bool {
	t.Helper()
	allowed := false
	for _, s := range trust.Statement {
		if s.Effect != "Allow" {
			t.Fatalf("a trust statement's Effect is %q", s.Effect)
		}
		if !slices.ContainsFunc(s.Action, func(a string) bool { return like(a, r.action) }) {
			continue
		}
		if !slices.ContainsFunc(s.Principal[r.principalType], func(p string) bool { return principalMatches(p, r.principal) }) {
			continue
		}
		holds := true
		for op, keys := range s.Condition {
			for key, values := range keys {
				got, ok := r.context[key]
				switch op {
				case "StringEquals":
					holds = holds && ok && slices.Contains(values, got)
				case "StringLike":
					holds = holds && ok && slices.ContainsFunc(values, func(v string) bool { return like(v, got) })
				default:
					t.Fatalf("the trust uses the condition operator %s", op)
				}
			}
		}
		allowed = allowed || holds
	}
	return allowed
}

func principalMatches(trusted, caller string) bool {
	if account, ok := strings.CutSuffix(trusted, ":root"); ok && strings.HasPrefix(trusted, "arn:") {
		return strings.HasPrefix(caller, account+":")
	}
	return trusted == caller
}

// like is IAM's StringLike: * matches any run of characters, ? one.
func like(pattern, s string) bool {
	p, i, star, mark := 0, 0, -1, 0
	for i < len(s) {
		switch {
		case p < len(pattern) && (pattern[p] == '?' || pattern[p] == s[i]):
			p++
			i++
		case p < len(pattern) && pattern[p] == '*':
			star, mark = p, i
			p++
		case star >= 0:
			p = star + 1
			mark++
			i = mark
		default:
			return false
		}
	}
	for p < len(pattern) && pattern[p] == '*' {
		p++
	}
	return p == len(pattern)
}

// subject is the sub of a run's token under the default subject template,
// space:{spaceId}:{callerType}:{callerId}:run_type:{runType}:scope:{scope}.
// ref: internal/access/core/federation/subject.go DefaultSubjectTemplate
func subject(space, stack, runType, scope string) string {
	return "space:" + space + ":stack:" + stack + ":run_type:" + runType + ":scope:" + scope
}

// tokenRun is the AssumeRoleWithWebIdentity of a run of stack in space
// with a token of the example's issuer and audience.
func (x example) tokenRun(space, stack, runType, scope string) request {
	return request{
		action: "sts:AssumeRoleWithWebIdentity", principalType: "Federated", principal: oidcProvider,
		context: map[string]string{x.issuerKey + ":aud": x.audience, x.issuerKey + ":sub": subject(space, stack, runType, scope)},
	}
}

// assume is an AssumeRole as principal with externalID.
func assume(principal, externalID string) request {
	return request{action: "sts:AssumeRole", principalType: "AWS", principal: principal, context: map[string]string{"sts:ExternalId": externalID}}
}

// tagSession is the authorization STS adds to an AssumeRole whose caller's
// session carries transitive tags, as every EKS Pod Identity session does.
// It is evaluated without the call's external ID.
// ref: https://docs.aws.amazon.com/IAM/latest/UserGuide/id_session-tags.html § "Permissions required to add session tags"
func tagSession(principal string) request {
	return request{action: "sts:TagSession", principalType: "AWS", principal: principal}
}

// externalID is the server's external ID of a stack's side.
// ref: internal/cloud/core/integration/formats.go ExternalID
func externalID(slug, stack, side string) string {
	return slug + "@" + integration + "@" + stack + "@" + side
}

// runs are the run types and scopes a token path's run presents.
var runs = [][2]string{{"TRACKED", "read"}, {"TRACKED", "write"}, {"PROPOSED", "read"}, {"TASK", "write"}, {"DESTROY", "write"}}

// inAccount is what the root's data sources answer in the example's
// account, which holds the server's and the launchers' roles too.
var inAccount = strings.NewReplacer(
	"${data.aws_caller_identity.current.account_id}", "111111111111",
	"${data.aws_partition.current.partition}", "aws",
)

func trustOf(t *testing.T, e relyingparty.Evaluation, key string) document {
	t.Helper()
	in := instance(t, e, "aws_iam_role", key)
	in.Attributes = maps.Clone(in.Attributes)
	in.Attributes["assume_role_policy"] = cty.StringVal(inAccount.Replace(str(t, in, "assume_role_policy")))
	return policy(t, in, "assume_role_policy")
}

func byName(rps []relyingparty.RelyingParty) map[string]relyingparty.RelyingParty {
	out := map[string]relyingparty.RelyingParty{}
	for _, rp := range rps {
		out[rp.Name] = rp
	}
	return out
}

func TestUnitTheAWSRelyingPartiesPairEachPathWithARefusal(t *testing.T) {
	t.Parallel()
	x := exampleOf(t)
	e := evaluate(t, loadAWS(t), inputs(t))
	counts := map[string]map[string]int{}
	for _, rp := range e.RelyingParties {
		if rp.Cloud != "aws" || rp.Grant != "direct" || (rp.Expect != "granted" && rp.Expect != "refused") {
			t.Errorf("%s: cloud %q, grant %q, expect %q", rp.Name, rp.Cloud, rp.Grant, rp.Expect)
		}
		if counts[rp.CredentialIssuingPath] == nil {
			counts[rp.CredentialIssuingPath] = map[string]int{}
		}
		counts[rp.CredentialIssuingPath][rp.Expect]++
		if (rp.WorkerPoolCloud != "") != (rp.CredentialIssuingPath == workerPath && rp.Expect == "granted") {
			t.Errorf("%s: worker_pool_cloud %q on %s, expect %s", rp.Name, rp.WorkerPoolCloud, rp.CredentialIssuingPath, rp.Expect)
		}
	}
	for _, path := range []string{tokenPath, serverPath, workerPath} {
		if counts[path]["granted"] == 0 || counts[path]["refused"] == 0 {
			t.Errorf("%s has %v, want a granted and a refused relying party", path, counts[path])
		}
	}
	if len(counts) != 3 {
		t.Errorf("the paths are %v, want only the three credential issuing paths", slices.Sorted(maps.Keys(counts)))
	}
	if got := len(counts[workerPath]); got != 2 || counts[workerPath]["granted"] != 3 {
		t.Errorf("%s = %v, want a granted relying party per worker pool cloud", workerPath, counts[workerPath])
	}

	// Every role reads exactly one parameter, its own, and nothing else.
	roles := e.Instances("aws_iam_role")
	if len(roles) != len(e.RelyingParties) {
		t.Errorf("%d roles for %d relying parties", len(roles), len(e.RelyingParties))
	}
	for _, typ := range []string{"aws_iam_role_policy_attachment", "aws_iam_policy", "aws_iam_role_policies_exclusive"} {
		if n := len(e.Instances(typ)); n != 0 {
			t.Errorf("the root has %d %s, which would widen a role", n, typ)
		}
	}
	policies := map[string][]relyingparty.Instance{}
	for _, p := range e.Instances("aws_iam_role_policy") {
		policies[str(t, p, "role")] = append(policies[str(t, p, "role")], p)
	}
	readers := map[string]string{}
	for _, role := range roles {
		for _, attr := range []string{"managed_policy_arns", "inline_policy"} {
			if _, ok := role.Attributes[attr]; ok {
				t.Errorf("%s sets %s", role.Address, attr)
			}
		}
		attached := policies[ref("aws_iam_role", "party", role.Key, "id")]
		if len(attached) != 1 {
			t.Errorf("%s has %d policies, want 1", role.Address, len(attached))
			continue
		}
		d := policy(t, attached[0], "policy")
		if len(d.Statement) != 1 {
			t.Errorf("%s's policy has %d statements, want 1", role.Address, len(d.Statement))
			continue
		}
		s := d.Statement[0]
		param := ref("aws_ssm_parameter", "value", role.Key, "arn")
		if s.Effect != "Allow" || !slices.Equal(s.Action, strings_{"ssm:GetParameter"}) || !slices.Equal(s.Resource, strings_{param}) || len(s.Condition) != 0 {
			t.Errorf("%s's policy = %+v, want ssm:GetParameter on %s alone", role.Address, s, param)
		}
		if other, taken := readers[s.Resource[0]]; taken {
			t.Errorf("%s and %s read the same parameter", other, role.Address)
		}
		readers[s.Resource[0]] = role.Address
	}

	// Every relying party names its role and its parameter, and answers
	// the hash of the value the parameter holds.
	for _, rp := range e.RelyingParties {
		param := instance(t, e, "aws_ssm_parameter", rp.Name)
		random := instance(t, e, "random_id", rp.Name)
		value := ref("random_id", "value", rp.Name, "hex")
		sum := sha256.Sum256([]byte(value))
		switch {
		case str(t, param, "name") != "/"+x.owner+"/federation/"+rp.Name || rp.Value.Locator != ref("aws_ssm_parameter", "value", rp.Name, "name"):
			t.Errorf("%s: locator %q, want the name of the parameter %q", rp.Name, rp.Value.Locator, str(t, param, "name"))
		case str(t, param, "type") != "String" || str(t, param, "value") != value:
			t.Errorf("%s: the parameter is %s holding %s, want a String holding %s", rp.Name, str(t, param, "type"), str(t, param, "value"), value)
		case !random.Attributes["byte_length"].Equals(cty.NumberIntVal(32)).True():
			t.Errorf("%s: the value has %#v random bytes, want 32", rp.Name, random.Attributes["byte_length"])
		case rp.Value.SHA256 != hex.EncodeToString(sum[:]):
			t.Errorf("%s: sha256 %q is not the hash of the parameter's value", rp.Name, rp.Value.SHA256)
		case rp.Principal.RoleARN != ref("aws_iam_role", "party", rp.Name, "arn") || rp.Principal.Region != "eu-north-1":
			t.Errorf("%s: principal %+v", rp.Name, rp.Principal)
		}
	}
}

func TestUnitEachAWSRelyingPartyAdmitsOnlyTheRunsItsPathPresents(t *testing.T) {
	t.Parallel()
	x := exampleOf(t)
	e := evaluate(t, loadAWS(t), inputs(t))
	rps := byName(e.RelyingParties)
	check := func(key string, r request, want bool, why string) {
		t.Helper()
		if got := admits(t, trustOf(t, e, key), r); got != want {
			t.Errorf("%s admits %s: %t, want %t (%+v)", key, why, got, want, r)
		}
	}

	token := rps["token"]
	for _, run := range runs {
		check("token", x.tokenRun(x.space, token.Stack, run[0], run[1]), true, "a run of its stack in the run space")
	}
	check("token", x.tokenRun(x.space, "infra", "TRACKED", "read"), false, "another stack's run")
	check("token", x.tokenRun("legacy", token.Stack, "TRACKED", "read"), false, "a run in another space")
	otherAccount := x.tokenRun(x.space, token.Stack, "TRACKED", "read")
	otherAccount.context[x.issuerKey+":aud"] = strings.TrimSuffix(x.audience, x.slug) + "other"
	check("token", otherAccount, false, "another account's token")
	otherIssuer := x.tokenRun(x.space, token.Stack, "TRACKED", "read")
	otherIssuer.principal = "arn:aws:iam::111111111111:oidc-provider/elsewhere.example.test"
	check("token", otherIssuer, false, "another issuer's token")

	server := rps["server"]
	for _, side := range []string{"read", "write"} {
		check("server", assume(x.server, externalID(x.slug, server.Stack, side)), true, "the server for its stack")
	}
	check("server", tagSession(x.server), true, "the tags of the server's session")
	check("server", tagSession(x.workers["aws"]), false, "the tags of a launcher's session")
	check("server", assume(x.server, externalID("other", server.Stack, "read")), false, "another account's external ID")
	check("server", assume(x.server, externalID(x.slug, "infra", "read")), false, "another stack's external ID")
	check("server", assume(x.workers["aws"], externalID(x.slug, server.Stack, "read")), false, "a launcher")

	for cloud, principal := range x.workers {
		key := "worker-" + cloud
		rp := rps[key]
		if rp.WorkerPoolCloud != cloud || rp.Principal.ExternalID == "" {
			t.Errorf("%s: worker_pool_cloud %q, external ID %q", key, rp.WorkerPoolCloud, rp.Principal.ExternalID)
		}
		check(key, assume(principal, rp.Principal.ExternalID), true, "its pool's launcher with the integration's external ID")
		check(key, tagSession(principal), true, "the tags of its pool's launcher's session")
		check(key, tagSession(x.server), false, "the tags of the server's session")
		check(key, assume(principal, "other"), false, "its pool's launcher with another external ID")
		check(key, assume(x.server, rp.Principal.ExternalID), false, "the server")
		for other, otherPrincipal := range x.workers {
			if other != cloud {
				check(key, assume(otherPrincipal, rp.Principal.ExternalID), false, "another pool's launcher")
			}
		}
	}
}

// leaves are a JSON document's strings by their path.
func leaves(prefix string, v any, out map[string]string) {
	switch v := v.(type) {
	case map[string]any:
		for k, e := range v {
			leaves(prefix+"."+k, e, out)
		}
	case []any:
		for i, e := range v {
			leaves(fmt.Sprintf("%s[%d]", prefix, i), e, out)
		}
	case string:
		out[prefix] = v
	}
}

func trustLeaves(t *testing.T, e relyingparty.Evaluation, key string) map[string]string {
	t.Helper()
	var doc any
	if err := json.Unmarshal([]byte(str(t, instance(t, e, "aws_iam_role", key), "assume_role_policy")), &doc); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	leaves("", doc, out)
	return out
}

// differences are the paths at which a and b differ.
func differences(a, b map[string]string) []string {
	var out []string
	for k := range a {
		if bv, ok := b[k]; !ok || bv != a[k] {
			out = append(out, k)
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func TestUnitEachAWSRefusalRefusesForItsOneValue(t *testing.T) {
	t.Parallel()
	x := exampleOf(t)
	e := evaluate(t, loadAWS(t), inputs(t))
	rps := byName(e.RelyingParties)
	check := func(key string, r request, want bool, why string) {
		t.Helper()
		if got := admits(t, trustOf(t, e, key), r); got != want {
			t.Errorf("%s admits %s: %t, want %t (%+v)", key, why, got, want, r)
		}
	}
	otherSpace := "other-" + x.owner

	t.Run("token-other-space differs from token in the space alone", func(t *testing.T) {
		t.Parallel()
		refusal := rps["token-other-space"]
		if refusal.Expect != "refused" || refusal.CredentialIssuingPath != tokenPath || refusal.Stack != rps["token"].Stack {
			t.Fatalf("token-other-space = %+v", refusal)
		}
		sub := ".Statement[0].Condition.StringLike." + x.issuerKey + ":sub"
		granted, refused := trustLeaves(t, e, "token"), trustLeaves(t, e, "token-other-space")
		if d := differences(granted, refused); !slices.Equal(d, []string{sub}) {
			t.Errorf("the trusts differ at %q, want only %s", d, sub)
		}
		if strings.Replace(granted[sub], "space:"+x.space+":", "space:"+otherSpace+":", 1) != refused[sub] {
			t.Errorf("the subjects %q and %q differ in more than the space", granted[sub], refused[sub])
		}
		for _, run := range runs {
			check("token-other-space", x.tokenRun(x.space, refusal.Stack, run[0], run[1]), false, "a run of the stack in the run space")
			check("token-other-space", x.tokenRun(otherSpace, refusal.Stack, run[0], run[1]), true, "the same run in the space it names")
		}
	})

	t.Run("server-other-stack differs from server in the stack alone", func(t *testing.T) {
		t.Parallel()
		refusal := rps["server-other-stack"]
		if refusal.Expect != "refused" || refusal.CredentialIssuingPath != serverPath || refusal.Stack != rps["server"].Stack {
			t.Fatalf("server-other-stack = %+v", refusal)
		}
		id := ".Statement[0].Condition.StringLike.sts:ExternalId"
		granted, refused := trustLeaves(t, e, "server"), trustLeaves(t, e, "server-other-stack")
		if d := differences(granted, refused); !slices.Equal(d, []string{id}) {
			t.Errorf("the trusts differ at %q, want only %s", d, id)
		}
		for _, side := range []string{"read", "write"} {
			check("server-other-stack", tagSession(x.server), true, "the tags of the server's session")
			check("server-other-stack", assume(x.server, externalID(x.slug, refusal.Stack, side)), false, "the server for the stack")
			check("server-other-stack", assume(x.server, externalID(x.slug, "fed-aws-elsewhere", side)), true, "the server for the stack it names")
		}
	})

	t.Run("worker-untrusted trusts no launcher", func(t *testing.T) {
		t.Parallel()
		refusal := rps["worker-untrusted"]
		if refusal.Expect != "refused" || refusal.CredentialIssuingPath != workerPath || refusal.Principal.ExternalID != rps["worker-aws"].Principal.ExternalID {
			t.Fatalf("worker-untrusted = %+v", refusal)
		}
		trust := trustOf(t, e, "worker-untrusted")
		for _, s := range trust.Statement {
			for _, p := range s.Principal["AWS"] {
				if p == x.server || slices.Contains(slices.Collect(maps.Values(x.workers)), p) {
					t.Errorf("worker-untrusted names %s", p)
				}
			}
		}
		if d := differences(trustLeaves(t, e, "worker-aws"), trustLeaves(t, e, "worker-untrusted")); len(d) != 3 {
			t.Errorf("worker-untrusted and worker-aws differ at %q, want the principal of each statement and the external ID", d)
		}
		for cloud, principal := range x.workers {
			check("worker-untrusted", tagSession(principal), true, cloud+"'s launcher's session tags, so the external ID alone refuses it")
			check("worker-untrusted", assume(principal, refusal.Principal.ExternalID), false, cloud+"'s launcher with the integration's external ID")
		}
		check("worker-untrusted", assume(x.workers["aws"], x.owner+"-no-pool"), true, "a principal of the account with the external ID it names")
	})
}

func TestUnitTheAWSRootCreatesNoWorkerRoleForADetachedPool(t *testing.T) {
	t.Parallel()
	e := evaluate(t, loadAWS(t), inputs(t, func(doc map[string]any) {
		doc["worker_principal_arns"].(map[string]any)["gcp"] = nil //nolint:forcetypeassert // the example's shape
	}))
	rps := byName(e.RelyingParties)
	if _, ok := rps["worker-gcp"]; ok {
		t.Error("a detached gcp pool has a relying party")
	}
	for _, key := range []string{"worker-aws", "worker-azure", "worker-untrusted"} {
		if _, ok := rps[key]; !ok {
			t.Errorf("no %s", key)
		}
	}
	for _, typ := range []string{"aws_iam_role", "aws_ssm_parameter", "random_id", "aws_iam_role_policy"} {
		for _, in := range e.Instances(typ) {
			if in.Key == "worker-gcp" {
				t.Errorf("%s exists for a detached pool", in.Address)
			}
		}
	}
}

// valueLeaks are the output strings that hold a parameter's value: the
// random value or the parameter's value attribute, other than hashed.
func valueLeaks(outputs map[string]cty.Value) []string {
	var found []string
	for name, v := range outputs {
		raw, err := ctyjson.Marshal(v, v.Type())
		if err != nil {
			found = append(found, name+": "+err.Error())
			continue
		}
		var doc any
		_ = json.Unmarshal(raw, &doc)
		all := map[string]string{}
		leaves(name, doc, all)
		for path, s := range all {
			if strings.Contains(s, "${random_id.") || regexp.MustCompile(`\$\{aws_ssm_parameter\.[^}]*\.(value|insecure_value)\}`).MatchString(s) {
				found = append(found, path+" = "+s)
			}
		}
	}
	slices.Sort(found)
	return found
}

func TestUnitNoAWSOutputHoldsAParameterValue(t *testing.T) {
	t.Parallel()
	e := evaluate(t, loadAWS(t), inputs(t))
	if leaks := valueLeaks(e.Outputs); len(leaks) != 0 {
		t.Errorf("outputs hold a value: %q", leaks)
	}
	t.Run("an output of the value is found", func(t *testing.T) {
		t.Parallel()
		for _, leak := range []string{"random_id.value[key].hex", "aws_ssm_parameter.value[key].value"} {
			fsys := mutated(t, "outputs.tf", "sha256(random_id.value[key].hex)", leak)
			r, err := relyingparty.LoadFS(fsys)
			if err != nil {
				t.Fatal(err)
			}
			if leaks := valueLeaks(evaluate(t, r, inputs(t)).Outputs); len(leaks) == 0 {
				t.Errorf("an output of %s is not found", leak)
			}
		}
	})
}

// mutated is the aws root with old replaced by replacement in file.
func mutated(t *testing.T, file, old, replacement string) fstest.MapFS {
	t.Helper()
	return mutatedRoot(t, awsRoot, file, old, replacement)
}

// mutatedRoot is the root at dir with old replaced by replacement in file.
func mutatedRoot(t *testing.T, dir, file, old, replacement string) fstest.MapFS {
	t.Helper()
	fsys := fstest.MapFS{}
	for _, name := range []string{"main.tf", "outputs.tf", "variables.tf", "versions.tf"} {
		raw, err := repofiles.Read(t, dir+"/"+name)
		if err != nil {
			t.Fatal(err)
		}
		// A Windows checkout ends the root's lines with CRLF, and old and
		// replacement are written with LF.
		raw = bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
		if name == file {
			if !strings.Contains(string(raw), old) {
				t.Fatalf("%s holds no %q", file, old)
			}
			raw = []byte(strings.Replace(string(raw), old, replacement, 1))
		}
		fsys[name] = &fstest.MapFile{Data: raw}
	}
	return fsys
}

func TestUnitAWrongAWSTrustFailsTheRules(t *testing.T) {
	t.Parallel()
	x := exampleOf(t)
	tests := []struct {
		name, old, replacement string
		key                    string
		r                      request
		want                   bool
	}{
		{
			"a token trust of every space", `"space:${var.space_id}:stack`, `"space:*:stack`,
			"token", x.tokenRun("legacy", "fed-aws-token", "TRACKED", "read"), false,
		},
		{
			"a token trust without the audience", `StringEquals = { "${local.issuer_key}:aud" = var.audience }
            StringLike   = { "${local.issuer_key}:sub" = "space:${var.space_id}`, `StringLike   = { "${local.issuer_key}:sub" = "space:${var.space_id}`,
			"token", func() request {
				r := x.tokenRun(x.space, "fed-aws-token", "TRACKED", "read")
				r.context[x.issuerKey+":aud"] = "elsewhere/acme"
				return r
			}(), false,
		},
		{
			"a server trust of every stack", `"${var.account_slug}@*@${local.server_stack}@*"`, `"${var.account_slug}@*"`,
			"server", assume(x.server, externalID(x.slug, "infra", "read")), false,
		},
		{
			"a refusal that names the granted space", `space:${local.other_space}:stack`, `space:${var.space_id}:stack`,
			"token-other-space", x.tokenRun(x.space, "fed-aws-token", "TRACKED", "read"), false,
		},
		{
			"a worker trust of the account", `Principal = { AWS = arn }`, `Principal = { AWS = "arn:${local.partition}:iam::${local.account}:root" }`,
			"worker-aws", assume(x.server, x.owner+"-worker"), false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r, err := relyingparty.LoadFS(mutated(t, "main.tf", tt.old, tt.replacement))
			if err != nil {
				t.Fatal(err)
			}
			e := evaluate(t, r, inputs(t))
			if admits(t, trustOf(t, e, tt.key), tt.r) == tt.want {
				t.Errorf("the mutated %s still answers %t; the rules would not catch it", tt.key, tt.want)
			}
		})
	}
}

func TestUnitTheAWSRootRefusesInputsItsTrustsCannotHold(t *testing.T) {
	t.Parallel()
	set := func(name string, v any) func(map[string]any) {
		return func(doc map[string]any) { doc[name] = v }
	}
	owner := func(o string) func(map[string]any) {
		return func(doc map[string]any) {
			own := doc["ownership"].(map[string]any)                      //nolint:forcetypeassert // the example's shape
			own["owner"] = o                                              // the labels still name the example's owner
			own["labels"].(map[string]any)["io.infraweave.lab.owner"] = o //nolint:forcetypeassert // the example's shape
		}
	}
	worker := func(k string, v any) func(map[string]any) {
		return func(doc map[string]any) { doc["worker_principal_arns"].(map[string]any)[k] = v } //nolint:forcetypeassert // the example's shape
	}
	tests := []struct {
		name     string
		edit     func(map[string]any)
		variable string
	}{
		{"an audience of another host", set("audience", "elsewhere.infraweave.test/acme"), "audience"},
		{"an audience of another account", set("audience", "0a1b2c3d4e.infraweave.test/other"), "audience"},
		{"an issuer over http", set("issuer", "http://0a1b2c3d4e.infraweave.test"), "issuer"},
		{"an issuer with a trailing slash", set("issuer", "https://0a1b2c3d4e.infraweave.test/"), "issuer"},
		{"an issuer with a wildcard", set("issuer", "https://*.infraweave.test"), "issuer"},
		{"an account slug with a wildcard", set("account_slug", "acme*"), "account_slug"},
		{"a space with a wildcard", set("space_id", "*"), "space_id"},
		{"a space with a colon", set("space_id", "fed:stack"), "space_id"},
		{"a server principal that is no role", set("server_principal_arn", "arn:aws:iam::111111111111:user/server"), "server_principal_arn"},
		{"a worker principal that is no role", worker("aws", "arn:aws:iam::111111111111:root"), "worker_principal_arns"},
		{
			"a missing worker pool cloud",
			func(doc map[string]any) { delete(doc["worker_principal_arns"].(map[string]any), "gcp") },
			"worker_principal_arns",
		}, //nolint:forcetypeassert // the example's shape
		{"another worker pool cloud", worker("oci", nil), "worker_principal_arns"},
		{"an owner that is not a run's", owner("someone"), "ownership"},
		{"an owner too long for IAM's role names", owner("iw-lab-" + strings.Repeat("a", 35)), "ownership"},
		{"labels of another owner", func(doc map[string]any) {
			doc["ownership"].(map[string]any)["labels"] = map[string]any{"io.infraweave.lab.owner": "iw-lab-other"} //nolint:forcetypeassert // the example's shape
		}, "ownership"},
		{
			"a role scope without a path",
			set("role_scope", map[string]any{"iam_path": "infraweave-workers", "permissions_boundary": "arn:aws:iam::111111111111:policy/b"}),
			"role_scope",
		},
	}
	r := loadAWS(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := r.Evaluate(inputs(t, tt.edit))
			if err == nil || !strings.Contains(err.Error(), "var."+tt.variable) {
				t.Errorf("Evaluate = %v, want var.%s refused", err, tt.variable)
			}
		})
	}
}

// grantPattern is the name pattern a grant's resource ends with, after
// marker.
func grantPattern(t *testing.T, file, marker string) string {
	t.Helper()
	raw, err := repofiles.Read(t, file)
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(regexp.QuoteMeta(marker) + `([^"]+)"`).FindSubmatch(raw)
	if m == nil {
		t.Fatalf("%s grants nothing after %s", file, marker)
	}
	return string(m[1])
}

func TestUnitTheAWSRolesAndParametersAreTheOnesTheCIRoleAndTheReaperManage(t *testing.T) {
	t.Parallel()
	x := exampleOf(t)
	roleGrant := grantPattern(t, ciGrant, "role${var.iam_path}")
	ciParameters := grantPattern(t, ciGrant, ":parameter/")
	reaperParameters := grantPattern(t, reaperTF, ":parameter/")
	longest := "iw-lab-" + strings.Repeat("a", 34)
	for _, owner := range []string{x.owner, longest} {
		e := evaluate(t, loadAWS(t), inputs(t, func(doc map[string]any) {
			own := doc["ownership"].(map[string]any) //nolint:forcetypeassert // the example's shape
			own["owner"] = owner
			own["labels"].(map[string]any)["io.infraweave.lab.owner"] = owner //nolint:forcetypeassert // the example's shape
		}))
		for _, role := range e.Instances("aws_iam_role") {
			name := str(t, role, "name")
			if len(name) > 64 || name != owner+"-fed-"+role.Key || !like(roleGrant, name) {
				t.Errorf("%s is named %q (%d characters), want %s-fed-%s within 64 and the CI grant's %s", role.Address, name, len(name), owner, role.Key, roleGrant)
			}
			// The reaper lists roles by this path.
			if str(t, role, "path") != aws.RolePathPrefix || str(t, role, "path") != x.iamPath || str(t, role, "permissions_boundary") != x.boundary {
				t.Errorf("%s sits at %q with the boundary %q", role.Address, str(t, role, "path"), str(t, role, "permissions_boundary"))
			}
			if v, ok := role.Attributes["max_session_duration"]; ok && !v.IsNull() {
				t.Errorf("%s asks for %#v seconds; a chained session lasts an hour at most", role.Address, v)
			}
		}
		for _, p := range e.Instances("aws_ssm_parameter") {
			name := strings.TrimPrefix(str(t, p, "name"), "/")
			if !like(ciParameters, name) || !like(reaperParameters, name) {
				t.Errorf("%s is %q, outside the CI grant's %s or the reaper's %s", p.Address, name, ciParameters, reaperParameters)
			}
		}
	}
	unscoped := evaluate(t, loadAWS(t), inputs(t, func(doc map[string]any) { delete(doc, "role_scope") }))
	for _, role := range unscoped.Instances("aws_iam_role") {
		if str(t, role, "path") != "/" || !role.Attributes["permissions_boundary"].IsNull() {
			t.Errorf("an unscoped %s sits at %q with the boundary %#v", role.Address, str(t, role, "path"), role.Attributes["permissions_boundary"])
		}
	}
}

func TestUnitTheAWSInventoryListsEverythingTheReaperDeletes(t *testing.T) {
	t.Parallel()
	x := exampleOf(t)
	e := evaluate(t, loadAWS(t), inputs(t))
	raw, err := ctyjson.Marshal(e.Outputs["inventory"], e.Outputs["inventory"].Type())
	if err != nil {
		t.Fatal(err)
	}
	var inventory []struct {
		Kind      string `json:"kind"`
		ID        string `json:"id"`
		Scope     string `json:"scope"`
		Owner     string `json:"owner"`
		Lifecycle string `json:"lifecycle"`
		Owned     bool   `json:"owned"`
	}
	if err := json.Unmarshal(raw, &inventory); err != nil {
		t.Fatal(err)
	}
	listed := map[string]string{}
	order := aws.New(provider.CLI{}, "").DeletionOrder()
	for _, entry := range inventory {
		listed[entry.ID] = entry.Kind
		wantScope := "global"
		if entry.Kind == "ssm:parameter" {
			wantScope = "eu-north-1"
		}
		if !slices.Contains(order, entry.Kind) || entry.Scope != wantScope || !entry.Owned || entry.Owner != x.owner || entry.Lifecycle != "deployment" {
			t.Errorf("inventory entry %+v: its kind is not one the reaper deletes, or its scope or ownership is wrong", entry)
		}
	}
	want := map[string]string{oidcProvider: "iam:oidc-provider"}
	for _, role := range e.Instances("aws_iam_role") {
		want[ref("aws_iam_role", "party", role.Key, "arn")] = "iam:role"
	}
	for _, p := range e.Instances("aws_ssm_parameter") {
		want[ref("aws_ssm_parameter", "value", p.Key, "arn")] = "ssm:parameter"
	}
	if !maps.Equal(listed, want) || len(inventory) != len(want) {
		t.Errorf("inventory = %v\nwant %v", listed, want)
	}
	if got := loadAWS(t).Resources(); !slices.Equal(slices.Sorted(maps.Keys(got)), []string{
		"aws_iam_openid_connect_provider", "aws_iam_role", "aws_iam_role_policy", "aws_ssm_parameter",
		"data.aws_caller_identity", "data.aws_partition", "random_id",
	}) {
		t.Errorf("the root's resources are %v; a new kind needs an inventory entry and a reaper deletion", got)
	}
}
