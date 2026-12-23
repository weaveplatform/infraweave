package relyingparty_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	ctyjson "github.com/zclconf/go-cty/cty/json"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/gcp"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/providertest"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/relyingparty"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

const (
	gcpRoot     = "test/terraform/cloud/credential-federation/gcp"
	gcpInputs   = "internal/devtools/lab/relyingparty/testdata/gcp.inputs.json"
	gcpProvider = "test/fixtures/federation/gcp/provider.json"
)

// gcpParties are the relying parties the root declares with every pool
// attached.
var gcpParties = []string{
	"server", "server-ungranted", "token-direct", "token-impersonated", "token-other-space",
	"worker-aws", "worker-azure", "worker-gcp", "worker-untrusted",
}

// gcpBuckets are the buckets, one per relying party but the worker ones,
// which share one.
var gcpBuckets = []string{"server", "server-ungranted", "token-direct", "token-impersonated", "token-other-space", "worker", "worker-untrusted"}

func loadGCP(t *testing.T) relyingparty.Root {
	t.Helper()
	r, err := relyingparty.LoadFS(repofiles.FS(t, gcpRoot))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// gcpExample is the gcp example inputs as Go values.
type gcpExample struct {
	owner, project, number, issuer, audience, space string
	workers                                         map[string]workerIdentity
}

// workerIdentity is what a pool's launcher presents.
// tokenAudience is its token's aud, which on azure is not the audience it
// asks for.
type workerIdentity struct{ issuer, subject, audience, tokenAudience string }

func gcpExampleOf(t *testing.T) gcpExample {
	t.Helper()
	in := inputsOf(t, gcpInputs)
	x := gcpExample{
		owner: in["ownership"].GetAttr("owner").AsString(), project: in["project_id"].AsString(), number: in["project_number"].AsString(),
		issuer: in["issuer"].AsString(), audience: in["audience"].AsString(), space: in["space_id"].AsString(),
		workers: map[string]workerIdentity{},
	}
	for cloud, w := range in["worker_identities"].AsValueMap() {
		x.workers[cloud] = workerIdentity{w.GetAttr("issuer").AsString(), w.GetAttr("subject").AsString(), w.GetAttr("audience").AsString(), w.GetAttr("token_audience").AsString()}
	}
	return x
}

// gcpEval is a root evaluated for the example inputs with what Google Cloud
// computes in place of each reference: the names of the pool, the
// providers, the service accounts, the buckets and the objects.
type gcpEval struct {
	e        relyingparty.Evaluation
	x        gcpExample
	resolved *strings.Replacer
	pool     string
}

func gcpEvalOf(t *testing.T, r relyingparty.Root, edits ...func(map[string]any)) gcpEval {
	t.Helper()
	g := gcpEval{e: evaluate(t, r, inputsOf(t, gcpInputs, edits...)), x: gcpExampleOf(t)}
	for _, edit := range edits {
		doc := map[string]any{"project_id": g.x.project, "project_number": g.x.number}
		edit(doc)
		g.x.project, g.x.number = doc["project_id"].(string), doc["project_number"].(string) //nolint:forcetypeassert // the example's shape
	}
	poolID := str(t, instance(t, g.e, "google_iam_workload_identity_pool", ""), "workload_identity_pool_id")
	g.pool = "projects/" + g.x.number + "/locations/global/workloadIdentityPools/" + poolID
	pairs := make([]string, 0, 64)
	pairs = append(pairs, "${google_iam_workload_identity_pool.federation.workload_identity_pool_id}", poolID)
	for _, p := range g.e.Instances("google_iam_workload_identity_pool_provider") {
		pairs = append(pairs, ref("google_iam_workload_identity_pool_provider", "party", p.Key, "name"), g.pool+"/providers/"+p.Key)
	}
	for _, a := range g.e.Instances("google_service_account") {
		email := str(t, a, "account_id") + "@" + g.x.project + ".iam.gserviceaccount.com"
		pairs = append(pairs,
			ref("google_service_account", "party", a.Key, "email"), email,
			ref("google_service_account", "party", a.Key, "member"), "serviceAccount:"+email,
			ref("google_service_account", "party", a.Key, "name"), "projects/"+g.x.project+"/serviceAccounts/"+email,
		)
	}
	for _, b := range g.e.Instances("google_storage_bucket") {
		pairs = append(pairs, ref("google_storage_bucket", "party", b.Key, "name"), str(t, b, "name"))
	}
	for _, o := range g.e.Instances("google_storage_bucket_object") {
		pairs = append(pairs, ref("google_storage_bucket_object", "value", o.Key, "name"), str(t, o, "name"))
	}
	g.resolved = strings.NewReplacer(pairs...)
	return g
}

// value is an instance's attribute with every reference resolved.
func (g gcpEval) value(t *testing.T, in relyingparty.Instance, attr string) string {
	t.Helper()
	return g.resolved.Replace(str(t, in, attr))
}

// wif is a workload identity provider as Google Cloud holds it.
type wif struct {
	key, name, issuer, condition string
	audiences                    []string
	mapping                      map[string]string
}

func (g gcpEval) provider(t *testing.T, key string) wif {
	t.Helper()
	in := instance(t, g.e, "google_iam_workload_identity_pool_provider", key)
	if g.value(t, in, "workload_identity_pool_provider_id") != key || g.value(t, in, "workload_identity_pool_id") != lastPart(g.pool) {
		t.Fatalf("%s is not the provider %s of the pool", in.Address, key)
	}
	oidc := in.Blocks["oidc"]
	if len(oidc) != 1 {
		t.Fatalf("%s has %d oidc blocks", in.Address, len(oidc))
	}
	p := wif{key: key, name: g.pool + "/providers/" + key, condition: g.value(t, in, "attribute_condition"), mapping: map[string]string{}}
	p.issuer = oidc[0]["issuer_uri"].AsString()
	if aud := oidc[0]["allowed_audiences"]; !aud.IsNull() {
		for _, a := range aud.AsValueSlice() {
			p.audiences = append(p.audiences, a.AsString())
		}
	}
	for k, v := range in.Attributes["attribute_mapping"].AsValueMap() {
		p.mapping[k] = v.AsString()
	}
	for k, v := range in.Attributes {
		if !slices.Contains([]string{"workload_identity_pool_id", "workload_identity_pool_provider_id", "display_name", "attribute_mapping", "attribute_condition"}, k) {
			t.Errorf("%s sets %s = %#v, which no rule here reads", in.Address, k, v)
		}
	}
	return p
}

func lastPart(s string) string { return s[strings.LastIndex(s, "/")+1:] }

// accepted are the audiences a provider admits: its allowed audiences, or
// with none its own full resource name, with or without https:.
func (p wif) accepted() []string {
	if len(p.audiences) > 0 {
		return p.audiences
	}
	return []string{"//iam.googleapis.com/" + p.name, "https://iam.googleapis.com/" + p.name}
}

// gtoken is a token presented to Google's Security Token Service.
type gtoken struct {
	iss    string
	aud    []string
	claims map[string]string
}

// federated is the identity a token exchange answers: its google.subject
// and the attributes the mapping set.
type federated struct {
	subject string
	attrs   map[string]string
}

var conditionForm = regexp.MustCompile(`^(attribute|assertion)\.([A-Za-z_]+) == '([^'\\]*)'$`)

// exchange is Google's token exchange at p: the token's iss is the
// issuer exactly, one of its audiences is accepted, the mapping reads
// only the token's claims and sets a google.subject of at most 127
// bytes, and the condition holds. A mapping or a condition of a form
// these roots do not write fails the test, so a new one is read before it
// is trusted.
func exchange(t *testing.T, p wif, tok gtoken) (federated, bool) {
	t.Helper()
	if tok.iss != p.issuer || !slices.ContainsFunc(tok.aud, func(a string) bool { return slices.Contains(p.accepted(), a) }) {
		return federated{}, false
	}
	id := federated{attrs: map[string]string{}}
	for target, expr := range p.mapping {
		claim, ok := strings.CutPrefix(expr, "assertion.")
		if !ok || strings.ContainsAny(claim, ". ()") {
			t.Fatalf("%s maps %s from %q", p.key, target, expr)
		}
		v, present := tok.claims[claim]
		switch {
		case target == "google.subject":
			id.subject = v
		case strings.HasPrefix(target, "attribute."):
			if present {
				id.attrs[strings.TrimPrefix(target, "attribute.")] = v
			}
		default:
			t.Fatalf("%s maps the target %s", p.key, target)
		}
	}
	if id.subject == "" || len(id.subject) > 127 {
		return federated{}, false
	}
	m := conditionForm.FindStringSubmatch(p.condition)
	if m == nil {
		t.Fatalf("%s's condition %q is of a form these rules do not read", p.key, p.condition)
	}
	got, ok := id.attrs[m[2]], true
	if m[1] == "assertion" {
		got, ok = tok.claims[m[2]]
	}
	if !ok || got != m[3] {
		return federated{}, false
	}
	return id, true
}

// is reports whether member names id, an identity of pool.
func (id federated) is(pool, member string) bool {
	rest, ok := strings.CutPrefix(member, "principalSet://iam.googleapis.com/"+pool+"/")
	if ok {
		if rest == "*" {
			return true
		}
		attr, v, found := strings.Cut(strings.TrimPrefix(rest, "attribute."), "/")
		return strings.HasPrefix(rest, "attribute.") && found && id.attrs[attr] == v
	}
	sub, ok := strings.CutPrefix(member, "principal://iam.googleapis.com/"+pool+"/subject/")
	return ok && sub == id.subject
}

// reads reports whether a token exchanged at the provider key, then
// impersonating the service account account unless it is empty, may read
// the bucket key's object.
func (g gcpEval) reads(t *testing.T, key, account, bucket string, tok gtoken) bool {
	t.Helper()
	id, ok := exchange(t, g.provider(t, key), tok)
	if !ok {
		return false
	}
	reader := func(member string) bool { return id.is(g.pool, member) }
	if account != "" {
		sa := g.resolved.Replace(ref("google_service_account", "party", account, "name"))
		if !slices.ContainsFunc(g.e.Instances("google_service_account_iam_member"), func(m relyingparty.Instance) bool {
			return g.value(t, m, "service_account_id") == sa && g.value(t, m, "role") == "roles/iam.workloadIdentityUser" && reader(g.value(t, m, "member"))
		}) {
			return false
		}
		member := g.resolved.Replace(ref("google_service_account", "party", account, "member"))
		reader = func(m string) bool { return m == member }
	}
	name := g.resolved.Replace(ref("google_storage_bucket", "party", bucket, "name"))
	return slices.ContainsFunc(g.e.Instances("google_storage_bucket_iam_member"), func(m relyingparty.Instance) bool {
		return g.value(t, m, "bucket") == name && g.value(t, m, "role") == "roles/storage.objectViewer" && reader(g.value(t, m, "member"))
	})
}

// target is what a relying party's principal and value name: the provider,
// the service account and the bucket, by their keys.
func (g gcpEval) target(t *testing.T, rp relyingparty.RelyingParty) (key, account, bucket string) {
	t.Helper()
	key = lastPart(g.resolved.Replace(rp.Principal.WorkloadIdentityProvider))
	if sa := g.resolved.Replace(rp.Principal.ServiceAccount); sa != "" {
		account = strings.TrimPrefix(strings.Split(sa, "@")[0], lastPart(g.pool)+"-")
	}
	m := regexp.MustCompile(`^` + regexp.QuoteMeta("https://storage.googleapis.com/storage/v1/b/") + `([^/]+)/o/value\?alt=media$`).
		FindStringSubmatch(g.resolved.Replace(rp.Value.Locator))
	if m == nil {
		t.Fatalf("%s's locator %q is no object URL", rp.Name, g.resolved.Replace(rp.Value.Locator))
	}
	return key, account, strings.TrimPrefix(m[1], g.x.owner+"-fed-")
}

// run is the token of a run of stack in space, as the deployment signs it.
func (x gcpExample) run(space, stack, runType, scope string) gtoken {
	return gtoken{iss: x.issuer, aud: []string{x.audience}, claims: map[string]string{
		"sub": subject(space, stack, runType, scope), "spaceId": space, "callerId": stack, "scope": scope, "runType": runType,
	}}
}

// launcher is the token cloud's launcher presents for a relying party:
// on EKS and GKE for the provider's default audience, https: and its full
// resource name; on AKS for the integration's audience, for which Entra
// issues a token whose aud is the application's ID.
// ref: internal/agent/cloudauth/gcp.go
func (g gcpEval) launcher(cloud string, rp relyingparty.RelyingParty) gtoken {
	w := g.x.workers[cloud]
	aud := "https://iam.googleapis.com/" + g.resolved.Replace(rp.Principal.WorkloadIdentityProvider)
	if cloud == "azure" {
		if g.resolved.Replace(rp.Principal.Audience) != w.audience {
			return gtoken{iss: w.issuer, claims: map[string]string{"sub": w.subject}}
		}
		aud = w.tokenAudience
	}
	return gtoken{iss: w.issuer, aud: []string{aud}, claims: map[string]string{"sub": w.subject}}
}

// admitted reports whether rp's principal reads its object with tok.
func (g gcpEval) admitted(t *testing.T, rp relyingparty.RelyingParty, tok gtoken) bool {
	t.Helper()
	key, account, bucket := g.target(t, rp)
	return g.reads(t, key, account, bucket, tok)
}

func TestUnitTheGCPRelyingPartiesPairEachPathWithARefusal(t *testing.T) {
	t.Parallel()
	g := gcpEvalOf(t, loadGCP(t))
	rps := byName(g.e.RelyingParties)
	if got := slices.Sorted(maps.Keys(rps)); !slices.Equal(got, gcpParties) || len(g.e.RelyingParties) != len(gcpParties) {
		t.Fatalf("the relying parties are %q, want %q", got, gcpParties)
	}
	counts := map[string]map[string]int{}
	for _, rp := range g.e.RelyingParties {
		if counts[rp.CredentialIssuingPath] == nil {
			counts[rp.CredentialIssuingPath] = map[string]int{}
		}
		counts[rp.CredentialIssuingPath][rp.Expect]++
		wantGrant := "direct"
		if rp.CredentialIssuingPath == serverPath {
			wantGrant = map[string]string{"granted": "granted-at-run-time", "refused": "never"}[rp.Expect]
		}
		if rp.Cloud != "gcp" || rp.Grant != wantGrant {
			t.Errorf("%s: cloud %q, grant %q, want gcp and %q", rp.Name, rp.Cloud, rp.Grant, wantGrant)
		}
		if (rp.WorkerPoolCloud != "") != (rp.CredentialIssuingPath == workerPath && rp.Expect == "granted") {
			t.Errorf("%s: worker_pool_cloud %q on %s, expect %s", rp.Name, rp.WorkerPoolCloud, rp.CredentialIssuingPath, rp.Expect)
		}
	}
	want := map[string]map[string]int{
		tokenPath:  {"granted": 2, "refused": 1},
		serverPath: {"granted": 1, "refused": 1},
		workerPath: {"granted": 3, "refused": 1},
	}
	if !maps.EqualFunc(counts, want, maps.Equal) {
		t.Errorf("the paths hold %v, want %v", counts, want)
	}
	stacks := map[string]string{
		"token-impersonated": "fed-gcp-token", "token-direct": "fed-gcp-token", "token-other-space": "fed-gcp-token",
		"server": "fed-gcp-server", "server-ungranted": "fed-gcp-server",
		"worker-aws": "fed-gcp-worker-aws", "worker-azure": "fed-gcp-worker-azure", "worker-gcp": "fed-gcp-worker-gcp", "worker-untrusted": "fed-gcp-worker-untrusted",
	}
	for name, stack := range stacks {
		if rps[name].Stack != stack {
			t.Errorf("%s's stack = %q, want %q", name, rps[name].Stack, stack)
		}
	}

	// Every principal, written out with what Google Cloud computes.
	sa := func(key string) string {
		return "iwfed-4f27ed7b8e-" + key + "@fake-hosting-project.iam.gserviceaccount.com"
	}
	wifName := func(key string) string {
		return "projects/123456789012/locations/global/workloadIdentityPools/iwfed-4f27ed7b8e/providers/" + key
	}
	type principal struct{ provider, account, audience, project, bucket string }
	principals := map[string]principal{
		"token-impersonated": {provider: wifName("deployment"), account: sa("token")},
		"token-direct":       {provider: wifName("deployment")},
		"token-other-space":  {provider: wifName("other-space"), account: sa("token")},
		"server":             {project: "fake-hosting-project", bucket: g.x.owner + "-fed-server"},
		"server-ungranted":   {project: "fake-hosting-project", bucket: g.x.owner + "-fed-server-ungranted"},
		"worker-aws":         {provider: wifName("worker-aws"), account: sa("worker"), audience: g.x.workers["aws"].audience},
		"worker-azure":       {provider: wifName("worker-azure"), account: sa("worker"), audience: "api://AzureADTokenExchange"},
		"worker-gcp":         {provider: wifName("worker-gcp"), account: sa("worker"), audience: g.x.workers["gcp"].audience},
		"worker-untrusted":   {provider: wifName("worker-untrusted"), account: sa("worker"), audience: "https://iam.googleapis.com/" + wifName("worker-untrusted")},
	}
	for name, want := range principals {
		p := rps[name].Principal
		got := principal{
			g.resolved.Replace(p.WorkloadIdentityProvider), g.resolved.Replace(p.ServiceAccount), g.resolved.Replace(p.Audience),
			p.Project, g.resolved.Replace(p.Bucket),
		}
		if got != want || p.RoleARN != "" || p.ClientID != "" || p.TenantID != "" || p.Scope != "" {
			t.Errorf("%s's principal = %+v, want %+v", name, got, want)
		}
	}

	// Every relying party names its bucket's one object and answers the
	// hash of the random content the object holds.
	for _, rp := range g.e.RelyingParties {
		_, _, bucket := g.target(t, rp)
		wantBucket := rp.Name
		if rp.WorkerPoolCloud != "" {
			wantBucket = "worker"
		}
		object := instance(t, g.e, "google_storage_bucket_object", bucket)
		value := ref("random_id", "value", bucket, "hex")
		sum := sha256.Sum256([]byte(value))
		switch {
		case bucket != wantBucket:
			t.Errorf("%s reads the bucket %s, want %s", rp.Name, bucket, wantBucket)
		case str(t, object, "name") != "value" || str(t, object, "content") != value || g.value(t, object, "bucket") != g.x.owner+"-fed-"+bucket:
			t.Errorf("%s: the object is %v, want value holding %s in its bucket", rp.Name, object.Attributes, value)
		case !instance(t, g.e, "random_id", bucket).Attributes["byte_length"].Equals(cty.NumberIntVal(32)).True():
			t.Errorf("%s: the content is not 32 random bytes", rp.Name)
		case rp.Value.SHA256 != hex.EncodeToString(sum[:]):
			t.Errorf("%s: sha256 %q is not the hash of the object's content", rp.Name, rp.Value.SHA256)
		}
	}
	if got := keysOf(g.e.Instances("google_storage_bucket")); !slices.Equal(got, gcpBuckets) {
		t.Errorf("the buckets are %q, want %q", got, gcpBuckets)
	}

	// Each refusal is its granting twin with only what refuses it changed.
	t.Run("token-other-space differs from token-impersonated in the space alone", func(t *testing.T) {
		t.Parallel()
		r, gr := rps["token-other-space"], rps["token-impersonated"]
		r.Name, r.Expect, r.Value, r.Principal.WorkloadIdentityProvider = gr.Name, gr.Expect, gr.Value, gr.Principal.WorkloadIdentityProvider
		if !reflect.DeepEqual(r, gr) {
			t.Errorf("token-other-space differs from token-impersonated in more than its provider and value: %+v, %+v", r, gr)
		}
		refusal, granted := g.provider(t, "other-space"), g.provider(t, "deployment")
		if refusal.condition != strings.Replace(granted.condition, "'"+g.x.space+"'", "'other-4f27ed7b8e'", 1) {
			t.Errorf("the conditions %q and %q differ in more than the space", refusal.condition, granted.condition)
		}
		refusal.key, refusal.name, refusal.condition = granted.key, granted.name, granted.condition
		if !reflect.DeepEqual(refusal, granted) {
			t.Errorf("other-space differs from deployment in more than its condition: %+v, %+v", refusal, granted)
		}
	})
	t.Run("server-ungranted differs from server in the bucket alone", func(t *testing.T) {
		t.Parallel()
		r, gr := rps["server-ungranted"], rps["server"]
		r.Name, r.Expect, r.Grant, r.Value, r.Principal.Bucket = gr.Name, gr.Expect, gr.Grant, gr.Value, gr.Principal.Bucket
		if !reflect.DeepEqual(r, gr) {
			t.Errorf("server-ungranted differs from server in more than its bucket: %+v, %+v", r, gr)
		}
	})
	t.Run("worker-untrusted differs from worker-gcp in the subject alone", func(t *testing.T) {
		t.Parallel()
		r, gr := rps["worker-untrusted"], rps["worker-gcp"]
		r.Name, r.Expect, r.Value = gr.Name, gr.Expect, gr.Value
		r.WorkerPoolCloud, r.Stack, r.Principal.WorkloadIdentityProvider, r.Principal.Audience = gr.WorkerPoolCloud, gr.Stack, gr.Principal.WorkloadIdentityProvider, gr.Principal.Audience
		if !reflect.DeepEqual(r, gr) {
			t.Errorf("worker-untrusted differs from worker-gcp in more than its provider: %+v, %+v", r, gr)
		}
		refusal, granted := g.provider(t, "worker-untrusted"), g.provider(t, "worker-gcp")
		// Each admits exactly its own default audience.
		if !slices.Equal(granted.audiences, []string{"https://iam.googleapis.com/" + granted.name}) || len(refusal.audiences) != 0 {
			t.Errorf("worker-gcp admits %q and worker-untrusted %q, want each its own default audience", granted.audiences, refusal.audiences)
		}
		if refusal.condition != "assertion.sub == 'nobody-4f27ed7b8e'" || granted.condition != "assertion.sub == '"+g.x.workers["gcp"].subject+"'" {
			t.Errorf("the conditions are %q and %q", refusal.condition, granted.condition)
		}
		refusal.key, refusal.name, refusal.condition, refusal.audiences = granted.key, granted.name, granted.condition, granted.audiences
		if !reflect.DeepEqual(refusal, granted) {
			t.Errorf("worker-untrusted differs from worker-gcp in more than its subject: %+v, %+v", refusal, granted)
		}
	})
}

func TestUnitEachGCPRelyingPartyAdmitsOnlyTheRunsItsPathPresents(t *testing.T) {
	t.Parallel()
	g := gcpEvalOf(t, loadGCP(t))
	x := g.x
	rps := byName(g.e.RelyingParties)
	check := func(name string, tok gtoken, want bool, why string) {
		t.Helper()
		if got := g.admitted(t, rps[name], tok); got != want {
			t.Errorf("%s admits %s: %t, want %t (%+v)", name, why, got, want, tok)
		}
	}
	for _, name := range []string{"token-impersonated", "token-direct"} {
		for _, run := range runs {
			check(name, x.run(x.space, "fed-gcp-token", run[0], run[1]), true, "a run of its stack in the run space")
		}
		check(name, x.run(x.space, "infra", "TRACKED", "read"), false, "another stack's run")
		check(name, x.run("legacy", "fed-gcp-token", "TRACKED", "read"), false, "a run in another space")
		otherAccount := x.run(x.space, "fed-gcp-token", "TRACKED", "read")
		otherAccount.aud = []string{"0a1b2c3d4e.infraweave.test/other"}
		check(name, otherAccount, false, "another account's token")
		defaultAudience := x.run(x.space, "fed-gcp-token", "TRACKED", "read")
		defaultAudience.aud = []string{"https://iam.googleapis.com/" + g.resolved.Replace(rps[name].Principal.WorkloadIdentityProvider)}
		check(name, defaultAudience, false, "a token of the provider's default audience")
		for _, iss := range []string{"https://elsewhere.infraweave.test", x.issuer + "/"} {
			tok := x.run(x.space, "fed-gcp-token", "TRACKED", "read")
			tok.iss = iss
			check(name, tok, false, "a token of the issuer "+iss)
		}
		for cloud := range x.workers {
			check(name, g.launcher(cloud, rps["worker-"+cloud]), false, cloud+"'s launcher")
		}
	}
	// google.subject takes at most 127 bytes.
	long := x.run(x.space, "fed-gcp-token", "TRACKED", "read")
	long.claims["sub"] += ":" + strings.Repeat("x", 127)
	check("token-impersonated", long, false, "a subject over 127 bytes")

	// The refusal admits the same runs in the space it names, so it refuses
	// the run space's for the space alone.
	for _, run := range runs {
		check("token-other-space", x.run(x.space, "fed-gcp-token", run[0], run[1]), false, "a run of the stack in the run space")
		check("token-other-space", x.run("other-4f27ed7b8e", "fed-gcp-token", run[0], run[1]), true, "the same run in the space it names")
	}

	// Nothing in the root grants the server-assumed buckets.
	for _, name := range []string{"server", "server-ungranted"} {
		for _, m := range g.e.Instances("google_storage_bucket_iam_member") {
			if strings.HasSuffix(g.value(t, m, "bucket"), "-fed-"+name) {
				t.Errorf("%s grants %s", m.Address, name)
			}
		}
	}

	for cloud := range x.workers {
		rp := rps["worker-"+cloud]
		check(rp.Name, g.launcher(cloud, rp), true, "its pool's launcher")
		check("worker-untrusted", g.launcher(cloud, rps["worker-untrusted"]), false, cloud+"'s launcher")
		for other := range x.workers {
			if other != cloud {
				check(rp.Name, g.launcher(other, rp), false, other+"'s launcher")
			}
		}
		tok := g.launcher(cloud, rp)
		tok.claims["sub"] += "x"
		check(rp.Name, tok, false, "another identity of its pool's issuer")
		check(rp.Name, x.run(x.space, "fed-gcp-token", "TRACKED", "read"), false, "a run's token")
	}
	// The refusal exchanges a token of its issuer with the subject it names,
	// so it refuses every launcher for the subject alone.
	nobody := g.launcher("gcp", rps["worker-untrusted"])
	nobody.claims["sub"] = "nobody-4f27ed7b8e"
	if _, ok := exchange(t, g.provider(t, "worker-untrusted"), nobody); !ok {
		t.Error("worker-untrusted refuses the subject it names")
	}

	// A run's token never reaches the worker service account, and a
	// launcher's never the token one.
	if g.reads(t, "deployment", "worker", "worker", x.run(x.space, "fed-gcp-token", "TRACKED", "read")) {
		t.Error("a run impersonates the worker service account")
	}
	if g.reads(t, "worker-gcp", "token", "token-impersonated", g.launcher("gcp", rps["worker-gcp"])) {
		t.Error("a launcher impersonates the token service account")
	}
}

func TestUnitTheGCPRootCreatesNoWorkerProviderForADetachedPool(t *testing.T) {
	t.Parallel()
	g := gcpEvalOf(t, loadGCP(t), func(doc map[string]any) {
		if w, ok := doc["worker_identities"].(map[string]any); ok {
			w["azure"] = nil
		}
	})
	rps := byName(g.e.RelyingParties)
	if _, ok := rps["worker-azure"]; ok {
		t.Error("a detached azure pool has a relying party")
	}
	for _, key := range []string{"worker-aws", "worker-gcp", "worker-untrusted"} {
		if _, ok := rps[key]; !ok {
			t.Errorf("no %s", key)
		}
	}
	if got := keysOf(g.e.Instances("google_iam_workload_identity_pool_provider")); slices.Contains(got, "worker-azure") {
		t.Errorf("the providers are %q", got)
	}
	for _, m := range g.e.Instances("google_service_account_iam_member") {
		if strings.Contains(g.value(t, m, "member"), g.x.workers["azure"].subject) {
			t.Errorf("%s admits the detached pool's launcher", m.Address)
		}
	}
	if got := keysOf(g.e.Instances("google_storage_bucket")); !slices.Equal(got, gcpBuckets) {
		t.Errorf("the buckets are %q, want every bucket still", got)
	}
}

// gcpGrantViolations are the ways the root's IAM grants more than each
// principal its own buckets: every bucket member is objectViewer, every
// service account member workloadIdentityUser, no member names the
// server-assumed buckets, and no other IAM resource exists.
func gcpGrantViolations(t *testing.T, g gcpEval) []string {
	t.Helper()
	var out []string
	readers := map[string][]string{}
	for _, m := range g.e.Instances("google_storage_bucket_iam_member") {
		bucket := strings.TrimPrefix(g.value(t, m, "bucket"), g.x.owner+"-fed-")
		readers[bucket] = append(readers[bucket], g.value(t, m, "member"))
		if g.value(t, m, "role") != "roles/storage.objectViewer" {
			out = append(out, m.Address+" grants "+g.value(t, m, "role"))
		}
		if _, ok := m.Attributes["condition"]; ok {
			out = append(out, m.Address+" sets a condition")
		}
	}
	tokenSA, workerSA := "serviceAccount:iwfed-4f27ed7b8e-token@"+g.x.project+".iam.gserviceaccount.com",
		"serviceAccount:iwfed-4f27ed7b8e-worker@"+g.x.project+".iam.gserviceaccount.com"
	want := map[string][]string{
		"token-impersonated": {tokenSA}, "token-other-space": {tokenSA},
		"token-direct": {"principalSet://iam.googleapis.com/" + g.pool + "/attribute.caller/fed-gcp-token"},
		"worker":       {workerSA}, "worker-untrusted": {workerSA},
	}
	if !maps.EqualFunc(readers, want, slices.Equal) {
		out = append(out, "the bucket readers are not each principal's own buckets")
	}
	for _, m := range g.e.Instances("google_service_account_iam_member") {
		if g.value(t, m, "role") != "roles/iam.workloadIdentityUser" {
			out = append(out, m.Address+" grants "+g.value(t, m, "role"))
		}
		if member := g.value(t, m, "member"); strings.HasSuffix(member, "/*") || !strings.Contains(member, g.pool+"/") {
			out = append(out, m.Address+" admits "+member)
		}
	}
	for _, typ := range []string{
		"google_project_iam_member", "google_project_iam_binding", "google_project_iam_policy", "google_storage_bucket_iam_binding",
		"google_storage_bucket_iam_policy", "google_service_account_iam_binding", "google_service_account_iam_policy",
		"google_project_iam_custom_role", "google_service_account_key", "google_storage_bucket_access_control",
	} {
		if n := len(g.e.Instances(typ)); n != 0 {
			out = append(out, typ+" widens a grant")
		}
	}
	return out
}

func TestUnitTheGCPRootGrantsEachPrincipalOnlyItsOwnBuckets(t *testing.T) {
	t.Parallel()
	g := gcpEvalOf(t, loadGCP(t))
	if v := gcpGrantViolations(t, g); len(v) != 0 {
		t.Errorf("the grants: %q", v)
	}
	impersonators := map[string]string{}
	for _, m := range g.e.Instances("google_service_account_iam_member") {
		impersonators[g.value(t, m, "member")] = lastPart(g.value(t, m, "service_account_id"))
	}
	want := map[string]string{
		"principalSet://iam.googleapis.com/" + g.pool + "/attribute.caller/fed-gcp-token": "iwfed-4f27ed7b8e-token@fake-hosting-project.iam.gserviceaccount.com",
	}
	for _, w := range g.x.workers {
		want["principal://iam.googleapis.com/"+g.pool+"/subject/"+w.subject] = "iwfed-4f27ed7b8e-worker@fake-hosting-project.iam.gserviceaccount.com"
	}
	if !maps.Equal(impersonators, want) {
		t.Errorf("the impersonators = %v\nwant %v", impersonators, want)
	}
	for _, b := range g.e.Instances("google_storage_bucket") {
		for attr, want := range map[string]cty.Value{
			"uniform_bucket_level_access": cty.True, "public_access_prevention": cty.StringVal("enforced"), "force_destroy": cty.True,
			"location": cty.StringVal("us-central1"),
		} {
			if got, ok := b.Attributes[attr]; !ok || !got.RawEquals(want) {
				t.Errorf("%s's %s = %#v, want %#v", b.Address, attr, got, want)
			}
		}
	}
}

// objectLeaks are the output strings that hold an object's content: the
// random value or the object's content, other than hashed.
func objectLeaks(outputs map[string]cty.Value) []string {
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
			if strings.Contains(s, "${random_id.") || regexp.MustCompile(`\$\{google_storage_bucket_object\.[^}]*\.content\}`).MatchString(s) {
				found = append(found, path+" = "+s)
			}
		}
	}
	slices.Sort(found)
	return found
}

func TestUnitNoGCPOutputHoldsAnObjectsContent(t *testing.T) {
	t.Parallel()
	e := evaluate(t, loadGCP(t), inputsOf(t, gcpInputs))
	if leaks := objectLeaks(e.Outputs); len(leaks) != 0 {
		t.Errorf("outputs hold an object's content: %q", leaks)
	}
	t.Run("an output of the content is found", func(t *testing.T) {
		t.Parallel()
		for _, leak := range []string{"random_id.value[p.bucket].hex", "google_storage_bucket_object.value[p.bucket].content"} {
			r, err := relyingparty.LoadFS(mutatedRoot(t, gcpRoot, "outputs.tf", "sha256(random_id.value[p.bucket].hex)", leak))
			if err != nil {
				t.Fatal(err)
			}
			if leaks := objectLeaks(evaluate(t, r, inputsOf(t, gcpInputs)).Outputs); len(leaks) == 0 {
				t.Errorf("an output of %s is not found", leak)
			}
		}
	})
}

func TestUnitAWrongGCPTrustOrGrantFailsTheRules(t *testing.T) {
	t.Parallel()
	x := gcpExampleOf(t)
	trackedRead := x.run(x.space, "fed-gcp-token", "TRACKED", "read")
	tests := []struct {
		name, old, replacement string
		party                  string
		tok                    func(gcpEval) gtoken
		want                   bool
	}{
		{
			"a deployment provider of another space", `condition = "attribute.space == '${var.space_id}'"`, `condition = "attribute.space == 'legacy'"`,
			"token-impersonated", func(gcpEval) gtoken { return trackedRead }, true,
		},
		{
			"a deployment provider of the issuer with a slash",
			"deployment = {\n        issuer    = var.issuer", "deployment = {\n        issuer    = \"${var.issuer}/\"",
			"token-direct", func(gcpEval) gtoken { return trackedRead }, true,
		},
		{
			"a deployment provider of Google's default audience",
			"deployment = {\n        issuer    = var.issuer\n        audiences = [var.audience]", "deployment = {\n        issuer    = var.issuer\n        audiences = null",
			"token-impersonated", func(gcpEval) gtoken { return trackedRead }, true,
		},
		{
			"a refusal of the run space", `condition = "attribute.space == 'other-${local.short}'"`, `condition = "attribute.space == '${var.space_id}'"`,
			"token-other-space", func(gcpEval) gtoken { return trackedRead }, false,
		},
		{
			"a token impersonator of every caller",
			`"token/token-runs" = { account = "token", member = "principalSet://${local.pool_principal}/attribute.caller/${local.token_stack}" }`,
			`"token/token-runs" = { account = "token", member = "principalSet://${local.pool_principal}/*" }`,
			"token-impersonated", func(gcpEval) gtoken { return x.run(x.space, "infra", "TRACKED", "read") }, false,
		},
		{
			"a caller mapped from the space", `"attribute.caller" = "assertion.callerId"`, `"attribute.caller" = "assertion.spaceId"`,
			"token-direct", func(gcpEval) gtoken { return trackedRead }, true,
		},
		{
			"a worker provider of the deployment's issuer", "issuer    = w.issuer", "issuer    = var.issuer",
			"worker-gcp", func(g gcpEval) gtoken { return g.launcher("gcp", byName(g.e.RelyingParties)["worker-gcp"]) }, true,
		},
		{
			"a worker refusal of the gcp launcher",
			`condition = "assertion.sub == 'nobody-${local.short}'"`,
			`condition = "assertion.sub == '${var.worker_identities.gcp.subject}'"`,
			"worker-untrusted",
			func(g gcpEval) gtoken { return g.launcher("gcp", byName(g.e.RelyingParties)["worker-untrusted"]) },
			false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r, err := relyingparty.LoadFS(mutatedRoot(t, gcpRoot, "main.tf", tt.old, tt.replacement))
			if err != nil {
				t.Fatal(err)
			}
			g := gcpEvalOf(t, r)
			if g.admitted(t, byName(g.e.RelyingParties)[tt.party], tt.tok(g)) == tt.want {
				t.Errorf("the mutated %s still answers %t; the rules would not catch it", tt.party, tt.want)
			}
		})
	}
	grants := []struct{ name, file, old, replacement string }{
		{"a reader of the server bucket", "main.tf", `"token-direct/token-runs" = { bucket = "token-direct",`, `"token-direct/token-runs" = { bucket = "server",`},
		{"a wider role", "main.tf", `role     = "roles/storage.objectViewer"`, `role     = "roles/storage.objectAdmin"`},
		{"a service account of every bucket", "main.tf", `token  = ["token-impersonated", "token-other-space"]`, `token  = ["token-impersonated", "token-other-space", "worker"]`},
		{
			"an impersonator of the whole pool",
			"main.tf",
			`member  = "principal://${local.pool_principal}/subject/${w.subject}"`,
			`member  = "principalSet://${local.pool_principal}/*"`,
		},
		{"a token-creator grant", "main.tf", `role               = "roles/iam.workloadIdentityUser"`, `role               = "roles/iam.serviceAccountTokenCreator"`},
	}
	for _, tt := range grants {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r, err := relyingparty.LoadFS(mutatedRoot(t, gcpRoot, tt.file, tt.old, tt.replacement))
			if err != nil {
				t.Fatal(err)
			}
			if v := gcpGrantViolations(t, gcpEvalOf(t, r)); len(v) == 0 {
				t.Error("the mutated grants pass the rules")
			}
		})
	}
}

func TestUnitTheGCPRootRefusesInputsItsProvidersCannotHold(t *testing.T) {
	t.Parallel()
	set := func(name string, v any) func(map[string]any) {
		return func(doc map[string]any) { doc[name] = v }
	}
	worker := func(cloud string, v any) func(map[string]any) {
		return func(doc map[string]any) { doc["worker_identities"].(map[string]any)[cloud] = v } //nolint:forcetypeassert // the example's shape
	}
	workerAttr := func(cloud, attr, v string) func(map[string]any) {
		return func(doc map[string]any) {
			doc["worker_identities"].(map[string]any)[cloud].(map[string]any)[attr] = v //nolint:forcetypeassert // the example's shape
		}
	}
	tests := []struct {
		name     string
		edit     func(map[string]any)
		variable string
	}{
		{"a project ID of capitals", set("project_id", "Fake-Hosting-Project"), "project_id"},
		{"a project number that is no number", set("project_number", "fake"), "project_number"},
		{"a region that is a zone", set("region", "us-central1-a"), "region"},
		{"an audience of another host", set("audience", "elsewhere.infraweave.test/acme"), "audience"},
		{"an audience without the host", set("audience", "acme"), "audience"},
		{"an issuer over http", set("issuer", "http://0a1b2c3d4e.infraweave.test"), "issuer"},
		{"an issuer with a trailing slash", set("issuer", "https://0a1b2c3d4e.infraweave.test/"), "issuer"},
		{"a space with a quote", set("space_id", "fed'space"), "space_id"},
		{"a space with a colon", set("space_id", "fed:stack"), "space_id"},
		{"a space past google.subject's 127 bytes", set("space_id", strings.Repeat("s", 72)), "space_id"},
		{
			"a missing worker pool cloud",
			func(doc map[string]any) { delete(doc["worker_identities"].(map[string]any), "gcp") },
			"worker_identities",
		}, //nolint:forcetypeassert // the example's shape
		{"another worker pool cloud", worker("oci", nil), "worker_identities"},
		{"a worker issuer over http", workerAttr("gcp", "issuer", "http://accounts.google.com"), "worker_identities"},
		{"a worker subject with a quote", workerAttr("aws", "subject", "arn:aws:iam::111111111111:role/x' || true"), "worker_identities"},
		{"a worker subject past 127 bytes", workerAttr("aws", "subject", "a"+strings.Repeat("b", 127)), "worker_identities"},
		{"a worker audience with a quote", workerAttr("azure", "audience", "api://x'"), "worker_identities"},
		{"a worker token audience with a quote", workerAttr("azure", "token_audience", "x'"), "worker_identities"},
		{"an owner that is not a run's", withOwner("someone"), "ownership"},
		{"an owner past the bucket names' 63 characters", withOwner("iw-lab-" + strings.Repeat("a", 34)), "ownership"},
		{"an owner a bucket name refuses", withOwner("iw-lab-google"), "ownership"},
		{"labels of another owner", func(doc map[string]any) {
			doc["ownership"].(map[string]any)["labels"] = map[string]any{"io.infraweave.lab.owner": "iw-lab-other"} //nolint:forcetypeassert // the example's shape
		}, "ownership"},
		{"an expiry that is no time", func(doc map[string]any) {
			doc["ownership"].(map[string]any)["expires_at"] = "tomorrow" //nolint:forcetypeassert // the example's shape
		}, "ownership"},
	}
	r := loadGCP(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := r.Evaluate(inputsOf(t, gcpInputs, tt.edit))
			if err == nil || !strings.Contains(err.Error(), "var."+tt.variable) {
				t.Errorf("Evaluate = %v, want var.%s refused", err, tt.variable)
			}
		})
	}
	if _, err := r.Evaluate(inputsOf(t, gcpInputs, set("space_id", strings.Repeat("s", 71)))); err != nil {
		t.Errorf("the longest space is refused: %v", err)
	}
}

// Google's rules for what the root names.
var (
	poolOrProviderID = regexp.MustCompile(`^[a-z0-9-]{4,32}$`)
	accountID        = regexp.MustCompile(`^[a-z]([-a-z0-9]{4,28}[a-z0-9])$`)
	bucketName       = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,61}[a-z0-9]$`)
	labelKey         = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,62}$`)
	labelValue       = regexp.MustCompile(`^[a-z0-9_-]{0,63}$`)
)

func TestUnitTheGCPIdentifiersCarryTheShortIDAndFitTheirLimits(t *testing.T) {
	t.Parallel()
	x := gcpExampleOf(t)
	longest := "iw-lab-" + strings.Repeat("a", 33)
	if err := journal.CheckOwner(longest); err != nil {
		t.Fatalf("the longest owner is no run's: %v", err)
	}
	if fresh := journal.NewOwner(); len(fresh) > len(longest) {
		t.Fatalf("a new owner, %s, is longer than the root admits", fresh)
	}
	for _, owner := range []string{x.owner, longest} {
		e := evaluate(t, loadGCP(t), inputsOf(t, gcpInputs, withOwner(owner)))
		short := journal.ShortID(owner)
		pool := instance(t, e, "google_iam_workload_identity_pool", "")
		// A deleted pool keeps its ID for 30 days, so the ID is the run's.
		if id := str(t, pool, "workload_identity_pool_id"); id != "iwfed-"+short || !poolOrProviderID.MatchString(id) || strings.HasPrefix(id, "gcp-") {
			t.Errorf("the pool is %q, want iwfed-%s within Google's 4 to 32", id, short)
		}
		if n := len(str(t, pool, "display_name")); n > 32 {
			t.Errorf("the pool's display name is %d characters, past Google's 32", n)
		}
		if d := str(t, pool, "description"); len(d) > 256 || !slices.Contains(strings.Fields(d), owner) {
			t.Errorf("the pool's description %q does not carry the owner within 256 characters", d)
		}
		for _, p := range e.Instances("google_iam_workload_identity_pool_provider") {
			if id := str(
				t,
				p,
				"workload_identity_pool_provider_id",
			); id != p.Key || !poolOrProviderID.MatchString(id) || strings.HasPrefix(id, "gcp-") ||
				len(str(t, p, "display_name")) > 32 {
				t.Errorf("%s is %q, outside Google's provider IDs", p.Address, id)
			}
			if c := str(t, p, "attribute_condition"); len(c) > 4096 {
				t.Errorf("%s's condition is %d characters", p.Address, len(c))
			}
		}
		for _, a := range e.Instances("google_service_account") {
			id := str(t, a, "account_id")
			if id != "iwfed-"+short+"-"+a.Key || !accountID.MatchString(id) {
				t.Errorf("%s is %q (%d characters), want iwfed-%s-%s within Google's 6 to 30", a.Address, id, len(id), short, a.Key)
			}
			// The reaper deletes an account only with the owner as a word of
			// its display name.
			if d := str(t, a, "display_name"); len(d) > 100 || !slices.Contains(strings.Fields(d), owner) {
				t.Errorf("%s's display name %q does not carry the owner within 100 characters", a.Address, d)
			}
		}
		for _, b := range e.Instances("google_storage_bucket") {
			if n := str(t, b, "name"); n != owner+"-fed-"+b.Key || !bucketName.MatchString(n) || strings.Contains(n, "google") || strings.HasPrefix(n, "goog") {
				t.Errorf("%s is %q (%d characters), outside Cloud Storage's 3 to 63", b.Address, n, len(n))
			}
			for k, v := range b.Attributes["labels"].AsValueMap() {
				if !labelKey.MatchString(k) || !labelValue.MatchString(v.AsString()) {
					t.Errorf("%s's label %s = %q breaks Google's label rules", b.Address, k, v.AsString())
				}
			}
		}
	}
	// google.subject takes at most 127 bytes: every subject of the token
	// stack fits at the longest space, and the longest is exactly 127.
	longestSubject := 0
	for _, runType := range []string{"PROPOSED", "TRACKED", "TASK", "TESTING", "DESTROY"} {
		for _, scope := range []string{"read", "write"} {
			longestSubject = max(longestSubject, len(subject(strings.Repeat("s", 71), "fed-gcp-token", runType, scope)))
		}
	}
	if longestSubject != 127 {
		t.Errorf("the longest subject at the longest space is %d bytes, want google.subject's 127", longestSubject)
	}
	if n := len(subject("01JFEDSPACE000000000000000", "fed-gcp-token", "PROPOSED", "write")); n > 127 {
		t.Errorf("a run space's subject is %d bytes", n)
	}
}

func TestUnitTheGCPProvidersMapTheTokenAsTheFakesFixtureDoes(t *testing.T) {
	t.Parallel()
	raw, err := repofiles.Read(t, gcpProvider)
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		AttributeMapping map[string]string `json:"attributeMapping"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	g := gcpEvalOf(t, loadGCP(t))
	for _, key := range []string{"deployment", "other-space"} {
		p := g.provider(t, key)
		for target, claim := range fixture.AttributeMapping {
			if target == "attribute.spacePath" {
				// The root conditions on the space's ID, not its path.
				if _, ok := p.mapping[target]; ok {
					t.Errorf("%s maps %s", key, target)
				}
				continue
			}
			if p.mapping[target] != claim {
				t.Errorf("%s maps %s from %q, the fixture from %q", key, target, p.mapping[target], claim)
			}
		}
		if p.mapping["attribute.space"] != "assertion.spaceId" || len(p.mapping) != len(fixture.AttributeMapping) {
			t.Errorf("%s's mapping = %v", key, p.mapping)
		}
	}
}

func TestUnitTheGCPBucketsCarryTheOwnersLabelsAndExpiry(t *testing.T) {
	t.Parallel()
	x := gcpExampleOf(t)
	e := evaluate(t, loadGCP(t), inputsOf(t, gcpInputs))
	want := cty.ObjectVal(map[string]cty.Value{
		journal.GCPOwnerLabel:            cty.StringVal(x.owner),
		"io_infraweave_lab_workflow-run": cty.StringVal("4242"),
		"io_infraweave_lab_expires_at":   cty.StringVal("2026-12-16t18_00_00z"),
	})
	for _, b := range e.Instances("google_storage_bucket") {
		if got := b.Attributes["labels"]; !got.RawEquals(want) {
			t.Errorf("%s's labels = %#v, want the owner's labels and expiry", b.Address, got)
		}
	}
}

func TestUnitTheGCPInventoryListsEverythingTheReaperDeletes(t *testing.T) {
	t.Parallel()
	g := gcpEvalOf(t, loadGCP(t))
	raw, err := ctyjson.Marshal(g.e.Outputs["inventory"], g.e.Outputs["inventory"].Type())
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
	for _, entry := range inventory {
		listed[entry.ID] = entry.Kind
		if entry.Scope != "projects/"+g.x.project || !entry.Owned || entry.Owner != g.x.owner || entry.Lifecycle != "deployment" {
			t.Errorf("inventory entry %+v: its scope or ownership is wrong", entry)
		}
	}
	want := map[string]string{"${google_iam_workload_identity_pool.federation.id}": "workload-identity-pool"}
	for _, b := range gcpBuckets {
		want[ref("google_storage_bucket", "party", b, "name")] = "bucket"
	}
	for _, a := range []string{"token", "worker"} {
		want[ref("google_service_account", "party", a, "id")] = "service-account"
	}
	if !maps.Equal(listed, want) || len(inventory) != len(want) {
		t.Errorf("inventory = %v\nwant %v", listed, want)
	}
	// Everything else goes with what holds it: the providers with the pool,
	// the objects with their bucket and the IAM members with what they are
	// set on.
	if got := loadGCP(t).Resources(); !slices.Equal(slices.Sorted(maps.Keys(got)), []string{
		"google_iam_workload_identity_pool", "google_iam_workload_identity_pool_provider", "google_service_account",
		"google_service_account_iam_member", "google_storage_bucket", "google_storage_bucket_iam_member",
		"google_storage_bucket_object", "random_id",
	}) {
		t.Errorf("the root's resources are %v; a new kind needs an inventory entry and a reaper deletion", got)
	}
	// The kinds Google Cloud cannot label are read back by their IDs, as the
	// provider's resource IDs are: projects/<project ID>/...
	for _, kind := range []string{"workload-identity-pool", "service-account"} {
		if !slices.Contains(gcp.Unlabelled, kind) {
			t.Errorf("%s is not read back by its ID", kind)
		}
	}
}

func TestUnitTheGCPRelyingPartiesAreTheOnesTheReaperDeletes(t *testing.T) {
	t.Parallel()
	g := gcpEvalOf(t, loadGCP(t))
	ids := provider.Identifiers{gcp.ProjectIDKey: g.x.project, gcp.ProjectNumberKey: g.x.number, gcp.LocationKey: "us-central1"}
	// What a reap lists of the root: the buckets by the owner label, the
	// pool by its ID and the accounts by the owner's mark.
	pool := instance(t, g.e, "google_iam_workload_identity_pool", "")
	listed := make([]provider.Resource, 0, len(gcpBuckets)+3)
	for _, b := range g.e.Instances("google_storage_bucket") {
		listed = append(listed, provider.Resource{Kind: "bucket", ID: "//storage.googleapis.com/" + str(t, b, "name"), Owner: g.x.owner})
	}
	listed = append(listed, provider.Resource{
		Kind: "workload-identity-pool", ID: "projects/" + g.x.project + "/locations/global/workloadIdentityPools/" + str(t, pool, "workload_identity_pool_id"), Owner: g.x.owner,
	})
	instances := g.e.Instances("google_service_account")
	accounts := make([]map[string]string, 0, len(instances))
	for _, a := range instances {
		email := str(t, a, "account_id") + "@" + g.x.project + ".iam.gserviceaccount.com"
		listed = append(listed, provider.Resource{Kind: "service-account", ID: "projects/" + g.x.project + "/serviceAccounts/" + email, Owner: g.x.owner})
		accounts = append(accounts, map[string]string{"email": email, "displayName": str(t, a, "display_name")})
	}
	body, _ := json.Marshal(accounts)
	listing := []providertest.Rule{{CLI: "gcloud", Match: []string{"service-accounts list"}, Stdout: string(body)}}
	for _, r := range listed {
		if !slices.Contains(gcp.New(provider.CLI{}).DeletionOrder(), r.Kind) {
			t.Errorf("the reaper does not delete %s", r.Kind)
		}
		rec := providertest.NewRecorded(
			t,
			append(slices.Clone(listing), providertest.Rule{CLI: "gcloud", Match: []string{" delete "}}, providertest.Rule{CLI: "gcloud", Match: []string{"storage rm"}})...)
		if err := gcp.New(provider.CLI{Commands: rec}).Delete(t.Context(), ids, r); err != nil {
			t.Errorf("the reaper refuses %s: %v", r.ID, err)
		}
		if !slices.ContainsFunc(rec.Commands(), func(c string) bool { return strings.Contains(c, " delete ") || strings.Contains(c, "storage rm") }) {
			t.Errorf("the reaper ran no delete for %s: %q", r.ID, rec.Commands())
		}
		// Another owner's reap refuses it.
		other := r
		other.Owner = "iw-lab-fedcba9876543210fedcba9876543210"
		rec = providertest.NewRecorded(
			t,
			append(slices.Clone(listing), providertest.Rule{CLI: "gcloud", Match: []string{" delete "}}, providertest.Rule{CLI: "gcloud", Match: []string{"storage rm"}})...)
		err := gcp.New(provider.CLI{Commands: rec}).Delete(t.Context(), ids, other)
		if r.Kind != "bucket" && !errors.Is(err, gcp.ErrRefused) {
			t.Errorf("another owner's reap of %s = %v, want ErrRefused", r.ID, err)
		}
	}
}

// The roots that hold the gcp identities, and the landing zone that
// creates the federation project.
const (
	gcpLandingZone     = "test/terraform/cloud/landing-zone/gcp"
	gcpWorkersIdentity = "test/terraform/cloud/workers-identity/gcp"
	gcpReaperIdentity  = "test/terraform/cloud/reaper-identity/gcp"
)

// gcpIdentityRoots are the one-time roots whose identities, pools and
// service accounts live in the hosting environment's project.
var gcpIdentityRoots = []string{
	gcpWorkersIdentity, gcpReaperIdentity, "test/terraform/cloud/kek/gcp", "test/terraform/cloud/objectstore/gcp",
}

var quotedRole = regexp.MustCompile(`"(roles/[A-Za-z0-9_.]+)"`)

func TestUnitTheGCPRelyingPartiesAreTheOnesTheCIIdentityAndTheReaperManage(t *testing.T) {
	t.Parallel()
	// The landing zone creates the federation project beside the hosting
	// project and turns its audit logs on; the root applies into it.
	zone := parseHCL(t, gcpLandingZone+"/main.tf")
	fed := zone.block(t, "resource", "google_project", "federation")
	if zone.text(t, fed, "project_id") != "var.federation_project_id" {
		t.Error("the federation project is not federation_project_id")
	}
	for _, attr := range []string{"billing_account", "org_id", "folder_id"} {
		if zone.text(t, fed, attr) != zone.text(t, zone.block(t, "resource", "google_project", "lab"), attr) {
			t.Errorf("the federation project's %s is not the hosting environment's project's", attr)
		}
	}
	if zone.text(t, zone.block(t, "resource", "google_project_iam_audit_config", "data_access"), "project") != "google_project.federation.project_id" {
		t.Error("the Data Access audit logs are not the federation project's")
	}
	outputs := parseHCL(t, gcpLandingZone+"/outputs.tf")
	for name, want := range map[string]string{"federation_project_id": "google_project.federation.project_id", "federation_project_number": "google_project.federation.number"} {
		if outputs.text(t, outputs.block(t, "output", name), "value") != want {
			t.Errorf("landing-zone/gcp's %s is not %s", name, want)
		}
	}
	vars := parseHCL(t, gcpRoot+"/variables.tf")
	for name, output := range map[string]string{"project_id": "federation_project_id output", "project_number": "federation_project_number output"} {
		if d := vars.literal(t, vars.block(t, "variable", name), "description").AsString(); !strings.Contains(d, output) {
			t.Errorf("the root's %s is %q, not landing-zone/gcp's %s", name, d, output)
		}
	}

	// The CI service account holds, on the federation project alone, the
	// roles that create and delete everything the root makes, and none that
	// sets the project's IAM policy.
	grants := parseHCL(t, gcpWorkersIdentity+"/federation.tf")
	member := grants.block(t, "resource", "google_project_iam_member", "federation")
	if grants.text(t, member, "project") != "var.federation_project_id" || grants.text(t, member, "member") != "google_service_account.ci.member" {
		t.Fatal("the CI service account's federation roles are not on the federation project")
	}
	roles := map[string]bool{}
	for _, m := range quotedRole.FindAllStringSubmatch(grants.text(t, member, "for_each"), -1) {
		roles[m[1]] = true
	}
	covers := map[string]string{
		"google_iam_workload_identity_pool":          "roles/iam.workloadIdentityPoolAdmin",
		"google_iam_workload_identity_pool_provider": "roles/iam.workloadIdentityPoolAdmin",
		"google_service_account":                     "roles/iam.serviceAccountAdmin",
		"google_service_account_iam_member":          "roles/iam.serviceAccountAdmin",
		"google_storage_bucket":                      "roles/storage.admin",
		"google_storage_bucket_object":               "roles/storage.admin",
		"google_storage_bucket_iam_member":           "roles/storage.admin",
		"random_id":                                  "",
	}
	for typ := range loadGCP(t).Resources() {
		role, ok := covers[typ]
		if !ok || role != "" && !roles[role] {
			t.Errorf("no CI role on the federation project creates and deletes %s", typ)
		}
	}
	if !roles["roles/cloudasset.viewer"] {
		t.Error("the cleanup readback cannot search the federation project")
	}
	for role := range roles {
		if regexp.MustCompile(`(?i)owner|editor|projectIamAdmin|securityAdmin|roles/iam\.(admin|roleAdmin)|organization`).MatchString(role) {
			t.Errorf("the CI service account holds %s on the federation project", role)
		}
	}
	// Nothing else the CI's root grants names the federation project, and
	// no identity root creates a pool or a service account outside the hosting
	// project.
	for _, dir := range gcpIdentityRoots {
		for _, file := range []string{"main.tf", "platform.tf", "federation.tf", "versions.tf"} {
			if _, err := repofiles.Read(t, dir+"/"+file); err != nil {
				continue
			}
			f := parseHCL(t, dir+"/"+file)
			for _, b := range f.body.Blocks {
				project := ""
				if _, ok := b.Body.Attributes["project"]; ok {
					project = f.text(t, b.Body, "project")
				}
				switch {
				case b.Type == "provider" && project != "var.project_id":
					t.Errorf("%s/%s's provider applies into %q", dir, file, project)
				case len(b.Labels) == 2 && slices.Contains([]string{"google_service_account", "google_iam_workload_identity_pool"}, b.Labels[0]) && project != "":
					t.Errorf("%s/%s's %s.%s lives in %s", dir, file, b.Labels[0], b.Labels[1], project)
				case strings.Contains(project, "federation") && (dir != gcpWorkersIdentity || file != "federation.tf" || b.Labels[1] != "federation") &&
					(dir != gcpReaperIdentity || !strings.HasPrefix(b.Labels[1], "federation")):
					t.Errorf("%s/%s's %s.%s reaches the federation project", dir, file, b.Labels[0], b.Labels[1])
				}
			}
		}
	}

	// The reaper's own role in the federation project deletes the root's
	// kinds, and its identifiers name the federation project.
	reaper := parseHCL(t, gcpReaperIdentity+"/main.tf")
	if reaper.text(t, reaper.block(t, "resource", "google_project_iam_custom_role", "federation"), "project") != "var.federation_project_id" ||
		reaper.text(t, reaper.block(t, "resource", "google_project_iam_member", "federation"), "role") != "google_project_iam_custom_role.federation.id" {
		t.Error("the reaper's role is not bound on the federation project")
	}
	reaperOutputs := parseHCL(t, gcpReaperIdentity+"/outputs.tf")
	ids := strings.ReplaceAll(reaperOutputs.text(t, reaperOutputs.block(t, "output", "identifiers"), "value"), "\r\n", "\n")
	for key, v := range map[string]string{gcp.FederationProjectIDKey: "var.federation_project_id", gcp.FederationProjectNumberKey: "var.federation_project_number"} {
		if !regexp.MustCompile(`(?m)^\s*` + key + `\s*=\s*` + regexp.QuoteMeta(v) + `$`).MatchString(ids) {
			t.Errorf("the reaper's identifiers do not carry %s", key)
		}
	}
	order := gcp.New(provider.CLI{}).DeletionOrder()
	for _, kind := range []string{"bucket", "workload-identity-pool", "service-account"} {
		if !slices.Contains(order, kind) {
			t.Errorf("the reaper does not delete %s", kind)
		}
	}
}

const gcpBudget = "test/terraform/cloud/budget-alerts/gcp"

func TestUnitTheGCPBudgetCoversTheFederationProject(t *testing.T) {
	t.Parallel()
	main := parseHCL(t, gcpBudget+"/main.tf")
	budget := main.block(t, "resource", "google_billing_budget", "monthly")
	var filter *hclsyntax.Body
	for _, b := range budget.Blocks {
		if b.Type == "budget_filter" {
			filter = b.Body
		}
	}
	if filter == nil {
		t.Fatal("the budget has no filter")
	}
	ctx := &hcl.EvalContext{Variables: map[string]cty.Value{"var": cty.ObjectVal(map[string]cty.Value{
		"project_number": cty.StringVal("111111111111"), "federation_project_number": cty.StringVal("222222222222"),
	})}}
	got, diags := filter.Attributes["projects"].Expr.Value(ctx)
	if diags.HasErrors() {
		t.Fatal(diags)
	}
	want := cty.TupleVal([]cty.Value{cty.StringVal("projects/111111111111"), cty.StringVal("projects/222222222222")})
	if !got.RawEquals(want) {
		t.Errorf("the budget filters on %#v, want the hosting environment's and the federation project", got)
	}
	vars := parseHCL(t, gcpBudget+"/variables.tf")
	fed := vars.block(t, "variable", "federation_project_number")
	if _, ok := fed.Attributes["default"]; ok {
		t.Error("federation_project_number has a default, so the budget could miss the federation project")
	}
	if d := vars.literal(t, fed, "description").AsString(); !strings.Contains(d, "landing-zone/gcp's federation_project_number output") {
		t.Errorf("federation_project_number is %q, not landing-zone/gcp's output", d)
	}
	outputs := parseHCL(t, gcpLandingZone+"/outputs.tf")
	if outputs.text(t, outputs.block(t, "output", "federation_project_number"), "value") != "google_project.federation.number" {
		t.Error("landing-zone/gcp does not output the federation project's number")
	}
}
