package relyingparty_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/azure"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/relyingparty"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

const (
	azureRoot     = "test/terraform/cloud/credential-federation/azure"
	azureInputs   = "internal/devtools/lab/relyingparty/testdata/azure.inputs.json"
	azureFixtures = "test/fixtures/federation/azure/federated-credentials.json"
)

// The references the root's client configuration evaluates to.
const (
	callerTenant = "${data.azurerm_client_config.current.tenant_id}"
	callerObject = "${data.azurerm_client_config.current.object_id}"
	account      = "${azurerm_storage_account.federation.id}"
)

// azureParties are the relying parties the root declares.
var azureParties = []string{
	"server", "server-ungranted", "token", "token-other-stack",
	"worker-aws", "worker-azure", "worker-gcp", "worker-ungranted",
}

func loadAzure(t *testing.T) relyingparty.Root {
	t.Helper()
	r, err := relyingparty.LoadFS(repofiles.FS(t, azureRoot))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// azureExample is the azure example inputs as Go values.
type azureExample struct {
	owner, subscription, group, issuer, audience, space string
}

func azureExampleOf(t *testing.T) azureExample {
	t.Helper()
	in := inputsOf(t, azureInputs)
	return azureExample{
		owner: in["ownership"].GetAttr("owner").AsString(), subscription: in["subscription_id"].AsString(), group: in["resource_group_name"].AsString(),
		issuer: in["issuer"].AsString(), audience: in["audience"].AsString(), space: in["space_id"].AsString(),
	}
}

// withOwner sets the example's owner and the owner label together.
func withOwner(owner string) func(map[string]any) {
	return func(doc map[string]any) {
		own := doc["ownership"].(map[string]any)                          //nolint:forcetypeassert // the example's shape
		own["owner"] = owner                                              //nolint:forcetypeassert // the example's shape
		own["labels"].(map[string]any)["io.infraweave.lab.owner"] = owner //nolint:forcetypeassert // the example's shape
	}
}

// credential is a federated identity credential as Entra holds it.
type credential struct {
	name, issuer, subject string
	audiences             []string
}

// credentialsOf are the federated credentials of the identity key, by
// their names.
func credentialsOf(t *testing.T, e relyingparty.Evaluation, key string) map[string]credential {
	t.Helper()
	out := map[string]credential{}
	for _, in := range e.Instances("azurerm_federated_identity_credential") {
		if str(t, in, "user_assigned_identity_id") != ref("azurerm_user_assigned_identity", "token", key, "id") {
			continue
		}
		c := credential{name: str(t, in, "name"), issuer: str(t, in, "issuer"), subject: str(t, in, "subject")}
		aud := in.Attributes["audience"]
		if aud.IsNull() || !aud.CanIterateElements() {
			t.Fatalf("%s.audience is no list: %#v", in.Address, aud)
		}
		for _, a := range aud.AsValueSlice() {
			c.audiences = append(c.audiences, a.AsString())
		}
		if _, taken := out[c.name]; taken {
			t.Errorf("%s has two credentials named %s", key, c.name)
		}
		out[c.name] = c
	}
	return out
}

// token is the token a run presents to Entra, by the claims Entra compares.
type token struct {
	iss, sub string
	aud      []string
}

func (x azureExample) run(space, stack, runType, scope string) token {
	return token{iss: x.issuer, sub: subject(space, stack, runType, scope), aud: []string{x.audience}}
}

// entraAdmits reports whether Entra exchanges tok for the identity whose
// credentials are creds: one credential's issuer equals the token's iss,
// its subject the token's sub, byte for byte, and its one audience is
// among the token's aud. Entra has no wildcard, and a credential of more
// or fewer than one audience fails the test.
func entraAdmits(t *testing.T, creds map[string]credential, tok token) bool {
	t.Helper()
	for _, c := range creds {
		if len(c.audiences) != 1 {
			t.Fatalf("the credential %s has the audiences %q; Entra takes exactly one", c.name, c.audiences)
		}
		if c.issuer == tok.iss && c.subject == tok.sub && slices.Contains(tok.aud, c.audiences[0]) {
			return true
		}
	}
	return false
}

func TestUnitTheAzureRelyingPartiesStayWithinEntrasCredentialLimit(t *testing.T) {
	t.Parallel()
	e := evaluate(t, loadAzure(t), inputsOf(t, azureInputs))
	identities := e.Instances("azurerm_user_assigned_identity")
	if keys := keysOf(identities); !slices.Equal(keys, []string{"token", "token-other-stack"}) {
		t.Fatalf("the identities are %q, want token and token-other-stack", keys)
	}
	counted := 0
	for _, id := range identities {
		creds := credentialsOf(t, e, id.Key)
		counted += len(creds)
		// Entra takes at most 20 per identity; each holds the five run
		// types and scopes of its stack.
		if len(creds) > 20 || len(creds) != len(runs) {
			t.Errorf("%s has %d federated credentials, want %d and never more than 20", id.Key, len(creds), len(runs))
		}
		pairs := map[[2]string]bool{}
		for _, c := range creds {
			if pairs[[2]string{c.issuer, c.subject}] {
				t.Errorf("%s holds the issuer and subject of %s twice, which Entra refuses", id.Key, c.name)
			}
			pairs[[2]string{c.issuer, c.subject}] = true
			if len(c.audiences) != 1 {
				t.Errorf("%s's %s has %d audiences; Entra takes exactly one", id.Key, c.name, len(c.audiences))
			}
		}
	}
	if all := len(e.Instances("azurerm_federated_identity_credential")); all != counted {
		t.Errorf("%d federated credentials, %d of them on the token identities", all, counted)
	}
	for _, typ := range []string{"azuread_application", "azuread_application_federated_identity_credential", "azuread_service_principal"} {
		if n := len(e.Instances(typ)); n != 0 {
			t.Errorf("the root creates %d %s; the product creates the integrations' applications", n, typ)
		}
	}
}

func keysOf(instances []relyingparty.Instance) []string {
	out := make([]string, 0, len(instances))
	for _, in := range instances {
		out = append(out, in.Key)
	}
	slices.Sort(out)
	return out
}

func TestUnitEachAzureTokenIdentityTrustsExactlyTheSubjectsOfItsStacksRuns(t *testing.T) {
	t.Parallel()
	x := azureExampleOf(t)
	e := evaluate(t, loadAzure(t), inputsOf(t, azureInputs))

	// Every subject, written out: Entra compares each character.
	want := map[string]map[string]string{
		"token": {
			"tracked-read":  "space:fed-space:stack:fed-azure-token:run_type:TRACKED:scope:read",
			"tracked-write": "space:fed-space:stack:fed-azure-token:run_type:TRACKED:scope:write",
			"proposed-read": "space:fed-space:stack:fed-azure-token:run_type:PROPOSED:scope:read",
			"task-write":    "space:fed-space:stack:fed-azure-token:run_type:TASK:scope:write",
			"destroy-write": "space:fed-space:stack:fed-azure-token:run_type:DESTROY:scope:write",
		},
		"token-other-stack": {
			"tracked-read":  "space:fed-space:stack:fed-azure-elsewhere:run_type:TRACKED:scope:read",
			"tracked-write": "space:fed-space:stack:fed-azure-elsewhere:run_type:TRACKED:scope:write",
			"proposed-read": "space:fed-space:stack:fed-azure-elsewhere:run_type:PROPOSED:scope:read",
			"task-write":    "space:fed-space:stack:fed-azure-elsewhere:run_type:TASK:scope:write",
			"destroy-write": "space:fed-space:stack:fed-azure-elsewhere:run_type:DESTROY:scope:write",
		},
	}
	if x.space != "fed-space" {
		t.Fatalf("the example's space is %q; the subjects above are written for fed-space", x.space)
	}
	for key, subjects := range want {
		creds := credentialsOf(t, e, key)
		got := map[string]string{}
		for name, c := range creds {
			got[name] = c.subject
			if c.issuer != "https://0a1b2c3d4e.infraweave.test" || !slices.Equal(c.audiences, []string{"0a1b2c3d4e.infraweave.test/acme"}) {
				t.Errorf("%s's %s trusts the issuer %q for %q, want the example's issuer for its audience alone", key, name, c.issuer, c.audiences)
			}
		}
		if !maps.Equal(got, subjects) {
			t.Errorf("%s's subjects = %v\nwant %v", key, got, subjects)
		}
	}

	// The credentials take the fakes' form: each fixture credential's name,
	// and its subject with the fixture's space and stack replaced.
	raw, err := repofiles.Read(t, azureFixtures)
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []struct {
		Name    string `json:"name"`
		Subject string `json:"subject"`
	}
	if err := json.Unmarshal(raw, &fixtures); err != nil {
		t.Fatal(err)
	}
	if len(fixtures) != len(runs) {
		t.Fatalf("the fixture holds %d credentials, the runs are %d", len(fixtures), len(runs))
	}
	for _, f := range fixtures {
		sub, ok := strings.CutPrefix(f.Subject, "space:legacy:stack:infra:")
		if !ok {
			t.Fatalf("the fixture's %s has the subject %q", f.Name, f.Subject)
		}
		if got := want["token"][f.Name]; got != "space:fed-space:stack:fed-azure-token:"+sub {
			t.Errorf("token's %s = %q, want the fixture's form %q", f.Name, got, sub)
		}
	}

	// The product's runs of the stack are exchanged; nothing else is.
	trusted := credentialsOf(t, e, "token")
	for _, run := range runs {
		if !entraAdmits(t, trusted, x.run(x.space, "fed-azure-token", run[0], run[1])) {
			t.Errorf("token refuses a %s run's %s token", run[0], run[1])
		}
	}
	refused := map[string]token{
		"another stack's run":       x.run(x.space, "infra", "TRACKED", "read"),
		"a run in another space":    x.run("legacy", "fed-azure-token", "TRACKED", "read"),
		"a proposed run's write":    x.run(x.space, "fed-azure-token", "PROPOSED", "write"),
		"a testing run":             x.run(x.space, "fed-azure-token", "TESTING", "write"),
		"a run type in lower case":  x.run(x.space, "fed-azure-token", "tracked", "read"),
		"a module's run":            {iss: x.issuer, sub: "space:fed-space:module:fed-azure-token:run_type:TRACKED:scope:read", aud: []string{x.audience}},
		"another account's token":   {iss: x.issuer, sub: subject(x.space, "fed-azure-token", "TRACKED", "read"), aud: []string{"0a1b2c3d4e.infraweave.test/other"}},
		"Entra's default audience":  {iss: x.issuer, sub: subject(x.space, "fed-azure-token", "TRACKED", "read"), aud: []string{"api://AzureADTokenExchange"}},
		"another issuer's token":    {iss: "https://elsewhere.infraweave.test", sub: subject(x.space, "fed-azure-token", "TRACKED", "read"), aud: []string{x.audience}},
		"the issuer with a slash":   {iss: x.issuer + "/", sub: subject(x.space, "fed-azure-token", "TRACKED", "read"), aud: []string{x.audience}},
		"a subject with more after": {iss: x.issuer, sub: subject(x.space, "fed-azure-token", "TRACKED", "read") + ":x", aud: []string{x.audience}},
	}
	for why, tok := range refused {
		if entraAdmits(t, trusted, tok) {
			t.Errorf("token admits %s: %+v", why, tok)
		}
	}
	// A stack with its own OIDC audiences lists the account's first.
	if !entraAdmits(t, trusted, token{iss: x.issuer, sub: subject(x.space, "fed-azure-token", "TASK", "write"), aud: []string{x.audience, "api://AzureADTokenExchange"}}) {
		t.Error("token refuses a token whose aud lists the account's audience beside another")
	}
}

func TestUnitTheAzureRelyingPartiesPairEachPathWithARefusal(t *testing.T) {
	t.Parallel()
	x := azureExampleOf(t)
	e := evaluate(t, loadAzure(t), inputsOf(t, azureInputs))
	rps := byName(e.RelyingParties)
	if got := slices.Sorted(maps.Keys(rps)); !slices.Equal(got, azureParties) || len(e.RelyingParties) != len(azureParties) {
		t.Fatalf("the relying parties are %q, want %q", got, azureParties)
	}
	counts := map[string]map[string]int{}
	for _, rp := range e.RelyingParties {
		if counts[rp.CredentialIssuingPath] == nil {
			counts[rp.CredentialIssuingPath] = map[string]int{}
		}
		counts[rp.CredentialIssuingPath][rp.Expect]++
		wantGrant := map[string]string{"granted": "granted-at-run-time", "refused": "never"}[rp.Expect]
		if rp.CredentialIssuingPath == tokenPath {
			wantGrant = "direct"
		}
		if rp.Cloud != "azure" || rp.Grant != wantGrant {
			t.Errorf("%s: cloud %q, grant %q, want azure and %q", rp.Name, rp.Cloud, rp.Grant, wantGrant)
		}
		if (rp.WorkerPoolCloud != "") != (rp.CredentialIssuingPath == workerPath && rp.Expect == "granted") {
			t.Errorf("%s: worker_pool_cloud %q on %s, expect %s", rp.Name, rp.WorkerPoolCloud, rp.CredentialIssuingPath, rp.Expect)
		}
	}
	want := map[string]map[string]int{
		tokenPath:  {"granted": 1, "refused": 1},
		serverPath: {"granted": 1, "refused": 1},
		workerPath: {"granted": 3, "refused": 1},
	}
	if !maps.EqualFunc(counts, want, maps.Equal) {
		t.Errorf("the paths hold %v, want %v", counts, want)
	}
	stacks := map[string]string{
		"token": "fed-azure-token", "token-other-stack": "fed-azure-token", "server": "fed-azure-server", "server-ungranted": "fed-azure-server",
		"worker-aws": "fed-azure-worker-aws", "worker-azure": "fed-azure-worker-azure", "worker-gcp": "fed-azure-worker-gcp", "worker-ungranted": "fed-azure-worker-ungranted",
	}
	for name, stack := range stacks {
		if rps[name].Stack != stack {
			t.Errorf("%s's stack = %q, want %q", name, rps[name].Stack, stack)
		}
	}
	for _, cloud := range []string{"aws", "azure", "gcp"} {
		if rps["worker-"+cloud].WorkerPoolCloud != cloud {
			t.Errorf("worker-%s's worker_pool_cloud = %q", cloud, rps["worker-"+cloud].WorkerPoolCloud)
		}
	}

	// A token principal is the identity a run's token is exchanged for; the
	// others are the container a gherkin step grants the integration's
	// application.
	for _, rp := range e.RelyingParties {
		var want relyingparty.Principal
		if rp.CredentialIssuingPath == tokenPath {
			want = relyingparty.Principal{
				ClientID:   ref("azurerm_user_assigned_identity", "token", rp.Name, "client_id"),
				TenantID:   ref("azurerm_user_assigned_identity", "token", rp.Name, "tenant_id"),
				Attributes: []string{"client_id", "tenant_id"},
			}
		} else {
			want = relyingparty.Principal{
				TenantID: callerTenant, SubscriptionID: x.subscription, Scope: ref("azurerm_storage_container", "party", rp.Name, "id"),
				Attributes: []string{"scope", "subscription_id", "tenant_id"},
			}
		}
		if !reflect.DeepEqual(rp.Principal, want) {
			t.Errorf("%s's principal = %+v, want %+v", rp.Name, rp.Principal, want)
		}
	}

	// Each refusing twin is its granting twin with only what refuses it
	// changed: on the token path the identity, which the refusal test
	// holds to the stack its credentials name, and on the others the
	// container, which no grant names.
	for refusal, granted := range map[string]string{"token-other-stack": "token", "server-ungranted": "server", "worker-ungranted": "worker-aws"} {
		r, g := rps[refusal], rps[granted]
		if r.Expect != "refused" || g.Expect != "granted" || r.CredentialIssuingPath != g.CredentialIssuingPath {
			t.Errorf("%s and %s are %+v and %+v", refusal, granted, r, g)
		}
		if refusal == "worker-ungranted" {
			g.WorkerPoolCloud, g.Stack = "", "fed-azure-worker-ungranted"
		}
		if g.Grant != "direct" {
			g.Grant = "never"
		}
		r.Name, r.Expect, r.Principal, r.Value = g.Name, g.Expect, g.Principal, g.Value
		if !reflect.DeepEqual(r, g) {
			t.Errorf("%s differs from %s in more than its principal and value: %+v, %+v", refusal, granted, r, g)
		}
	}

	// Every relying party names its container's one blob, and answers the
	// hash of the random content the blob holds.
	containers := map[string]bool{}
	for _, c := range e.Instances("azurerm_storage_container") {
		containers[c.Key] = true
		if str(t, c, "name") != c.Key || str(t, c, "storage_account_id") != account || str(t, c, "container_access_type") != "private" {
			t.Errorf("%s = %v, want a private container named %s in the account", c.Address, c.Attributes, c.Key)
		}
	}
	if !maps.Equal(containers, setOf(azureParties)) {
		t.Errorf("the containers are %v, want one per relying party", slices.Sorted(maps.Keys(containers)))
	}
	if n := len(e.Instances("azurerm_storage_blob")); n != len(azureParties) {
		t.Errorf("%d blobs, want one per relying party", n)
	}
	for _, rp := range e.RelyingParties {
		blob := instance(t, e, "azurerm_storage_blob", rp.Name)
		random := instance(t, e, "random_id", rp.Name)
		value := ref("random_id", "value", rp.Name, "hex")
		sum := sha256.Sum256([]byte(value))
		switch {
		case str(t, blob, "storage_container_id") != ref("azurerm_storage_container", "party", rp.Name, "id") || str(t, blob, "name") != "value":
			t.Errorf("%s: the blob is %s in %s, want value in its own container", rp.Name, str(t, blob, "name"), str(t, blob, "storage_container_id"))
		case str(t, blob, "type") != "Block" || str(t, blob, "source_content") != value:
			t.Errorf("%s: the blob is a %s blob holding %s, want a block blob holding %s", rp.Name, str(t, blob, "type"), str(t, blob, "source_content"), value)
		case !random.Attributes["byte_length"].Equals(cty.NumberIntVal(32)).True():
			t.Errorf("%s: the content has %#v random bytes, want 32", rp.Name, random.Attributes["byte_length"])
		case rp.Value.Locator != ref("azurerm_storage_blob", "value", rp.Name, "url"):
			t.Errorf("%s: locator %q, want the blob's URL", rp.Name, rp.Value.Locator)
		case rp.Value.SHA256 != hex.EncodeToString(sum[:]):
			t.Errorf("%s: sha256 %q is not the hash of the blob's content", rp.Name, rp.Value.SHA256)
		}
	}
}

func setOf(names []string) map[string]bool {
	out := map[string]bool{}
	for _, n := range names {
		out[n] = true
	}
	return out
}

// grantViolations are the ways the root's role assignments grant more
// than the token identities their own container: every assignment is a
// token identity's Storage Blob Data Reader on its container, or the
// applier's Storage Blob Data Contributor on the account it writes the
// blobs into, and none names the container of a relying party whose
// principal the product creates.
func grantViolations(t *testing.T, e relyingparty.Evaluation) []string {
	t.Helper()
	var out []string
	readers := map[string]bool{}
	for _, a := range e.Instances("azurerm_role_assignment") {
		scope := str(t, a, "scope")
		for _, name := range azureParties {
			if !strings.HasPrefix(name, "token") && scope == ref("azurerm_storage_container", "party", name, "id") {
				out = append(out, a.Address+" is assigned on the container "+name)
			}
		}
		for _, attr := range []string{"role_definition_id", "condition", "condition_version", "delegated_managed_identity_resource_id"} {
			if v, ok := a.Attributes[attr]; ok && !v.IsNull() {
				out = append(out, a.Address+" sets "+attr)
			}
		}
		switch {
		case a.Name == "reader" && (a.Key == "token" || a.Key == "token-other-stack"):
			readers[a.Key] = true
			if scope != ref("azurerm_storage_container", "party", a.Key, "id") || str(t, a, "role_definition_name") != "Storage Blob Data Reader" ||
				str(t, a, "principal_id") != ref("azurerm_user_assigned_identity", "token", a.Key, "principal_id") || str(t, a, "principal_type") != "ServicePrincipal" {
				out = append(out, a.Address+" is not the identity's Storage Blob Data Reader on its container")
			}
		case a.Name == "writer" && a.Key == "":
			if scope != account || str(t, a, "role_definition_name") != "Storage Blob Data Contributor" || str(t, a, "principal_id") != callerObject {
				out = append(out, a.Address+" is not the applier's Storage Blob Data Contributor on the account")
			}
		default:
			out = append(out, a.Address+" is an assignment the root has no reason for")
		}
	}
	if !readers["token"] || !readers["token-other-stack"] {
		out = append(out, "a token identity is not granted its container")
	}
	for _, typ := range []string{"azurerm_role_definition", "azurerm_role_assignment_marketplace", "azurerm_pim_active_role_assignment"} {
		if n := len(e.Instances(typ)); n != 0 {
			out = append(out, typ+" widens a grant")
		}
	}
	return out
}

func TestUnitTheAzureRootGrantsOnlyTheTokenIdentities(t *testing.T) {
	t.Parallel()
	e := evaluate(t, loadAzure(t), inputsOf(t, azureInputs))
	if v := grantViolations(t, e); len(v) != 0 {
		t.Errorf("the grants: %q", v)
	}
	if n := len(e.Instances("azurerm_role_assignment")); n != 3 {
		t.Errorf("%d role assignments, want the two readers and the writer", n)
	}
	acct := instance(t, e, "azurerm_storage_account", "")
	for attr, want := range map[string]cty.Value{
		"shared_access_key_enabled": cty.False, "allow_nested_items_to_be_public": cty.False,
		"default_to_oauth_authentication": cty.True, "https_traffic_only_enabled": cty.True,
	} {
		if got, ok := acct.Attributes[attr]; !ok || !got.RawEquals(want) {
			t.Errorf("the account's %s = %#v, want %#v", attr, got, want)
		}
	}
	for _, attr := range []string{"public_network_access_enabled", "network_rules", "sas_policy"} {
		if _, ok := acct.Attributes[attr]; ok {
			t.Errorf("the account sets %s, which the hosting root's account leaves alone", attr)
		}
	}
}

func TestUnitEachAzureRefusalRefusesForItsOneValue(t *testing.T) {
	t.Parallel()
	x := azureExampleOf(t)
	e := evaluate(t, loadAzure(t), inputsOf(t, azureInputs))
	granted, refusal := credentialsOf(t, e, "token"), credentialsOf(t, e, "token-other-stack")
	if !slices.Equal(slices.Sorted(maps.Keys(granted)), slices.Sorted(maps.Keys(refusal))) {
		t.Fatalf("token's credentials %v and token-other-stack's %v differ in name", slices.Sorted(maps.Keys(granted)), slices.Sorted(maps.Keys(refusal)))
	}
	for name, g := range granted {
		r := refusal[name]
		if strings.Replace(g.subject, ":stack:fed-azure-token:", ":stack:fed-azure-elsewhere:", 1) != r.subject || g.issuer != r.issuer || !slices.Equal(g.audiences, r.audiences) {
			t.Errorf("token-other-stack's %s = %+v differs from token's %+v in more than the stack", name, r, g)
		}
	}
	for _, run := range runs {
		if entraAdmits(t, refusal, x.run(x.space, "fed-azure-token", run[0], run[1])) {
			t.Errorf("token-other-stack admits fed-azure-token's %s %s run", run[0], run[1])
		}
		if !entraAdmits(t, refusal, x.run(x.space, "fed-azure-elsewhere", run[0], run[1])) {
			t.Errorf("token-other-stack refuses the %s %s run of the stack it names, so it would refuse for more than the stack", run[0], run[1])
		}
	}
}

// blobLeaks are the output strings that hold a blob's content: the random
// value or the blob's source_content, other than hashed.
func blobLeaks(outputs map[string]cty.Value) []string {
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
			if strings.Contains(s, "${random_id.") || regexp.MustCompile(`\$\{azurerm_storage_blob\.[^}]*\.source_content\}`).MatchString(s) {
				found = append(found, path+" = "+s)
			}
		}
	}
	slices.Sort(found)
	return found
}

func TestUnitNoAzureOutputHoldsABlobsContent(t *testing.T) {
	t.Parallel()
	e := evaluate(t, loadAzure(t), inputsOf(t, azureInputs))
	if leaks := blobLeaks(e.Outputs); len(leaks) != 0 {
		t.Errorf("outputs hold a blob's content: %q", leaks)
	}
	t.Run("an output of the content is found", func(t *testing.T) {
		t.Parallel()
		for _, leak := range []string{"random_id.value[key].hex", "azurerm_storage_blob.value[key].source_content"} {
			r, err := relyingparty.LoadFS(mutatedRoot(t, azureRoot, "outputs.tf", "sha256(random_id.value[key].hex)", leak))
			if err != nil {
				t.Fatal(err)
			}
			if leaks := blobLeaks(evaluate(t, r, inputsOf(t, azureInputs)).Outputs); len(leaks) == 0 {
				t.Errorf("an output of %s is not found", leak)
			}
		}
	})
}

func TestUnitAWrongAzureCredentialOrGrantFailsTheRules(t *testing.T) {
	t.Parallel()
	x := azureExampleOf(t)
	trackedRead := x.run(x.space, "fed-azure-token", "TRACKED", "read")
	tests := []struct {
		name, old, replacement string
		key                    string
		tok                    token
		want                   bool
	}{
		{"a credential of every scope's read", `scope:${run.scope}`, `scope:read`, "token", x.run(x.space, "fed-azure-token", "TASK", "write"), true},
		{"a credential of a wildcard space", `"space:${var.space_id}:stack`, `"space:*:stack`, "token", trackedRead, true},
		{"a run type in lower case", `run_type = "TRACKED", scope = "read"`, `run_type = "tracked", scope = "read"`, "token", trackedRead, true},
		{"a credential of the issuer with a slash", `issuer                    = var.issuer`, `issuer                    = "${var.issuer}/"`, "token", trackedRead, true},
		{
			"a credential of Entra's default audience",
			`audience                  = [var.audience]`,
			`audience                  = ["api://AzureADTokenExchange"]`,
			"token",
			trackedRead,
			true,
		},
		{"a refusal of the granted stack", `token-other-stack = local.elsewhere_stack`, `token-other-stack = local.token_stack`, "token-other-stack", trackedRead, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r, err := relyingparty.LoadFS(mutatedRoot(t, azureRoot, "main.tf", tt.old, tt.replacement))
			if err != nil {
				t.Fatal(err)
			}
			e := evaluate(t, r, inputsOf(t, azureInputs))
			if entraAdmits(t, credentialsOf(t, e, tt.key), tt.tok) == tt.want {
				t.Errorf("the mutated %s still answers %t; the rules would not catch it", tt.key, tt.want)
			}
		})
	}
	grants := []struct{ name, old, replacement string }{
		{
			"a reader on the server's container",
			`scope                = azurerm_storage_container.party[each.key].id`,
			`scope                = azurerm_storage_container.party["server"].id`,
		},
		{"a reader of a wider role", `role_definition_name = "Storage Blob Data Reader"`, `role_definition_name = "Storage Blob Data Contributor"`},
		{"a reader on the account", `scope                = azurerm_storage_container.party[each.key].id`, `scope                = azurerm_storage_account.federation.id`},
		{
			"a writer for a token identity",
			`principal_id         = data.azurerm_client_config.current.object_id`,
			`principal_id         = azurerm_user_assigned_identity.token["token"].principal_id`,
		},
		{
			"a reader for every relying party",
			"resource \"azurerm_role_assignment\" \"reader\" {\n  for_each             = local.identities",
			"resource \"azurerm_role_assignment\" \"reader\" {\n  for_each             = local.parties",
		},
	}
	for _, tt := range grants {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r, err := relyingparty.LoadFS(mutatedRoot(t, azureRoot, "main.tf", tt.old, tt.replacement))
			if err != nil {
				t.Fatal(err)
			}
			e, err := r.Evaluate(inputsOf(t, azureInputs))
			if err == nil && len(grantViolations(t, e)) == 0 {
				t.Error("the mutated grants pass the rules")
			}
		})
	}
}

func TestUnitTheAzureRootRefusesInputsItsCredentialsCannotHold(t *testing.T) {
	t.Parallel()
	set := func(name string, v any) func(map[string]any) {
		return func(doc map[string]any) { doc[name] = v }
	}
	tests := []struct {
		name     string
		edit     func(map[string]any)
		variable string
	}{
		{"an audience of another host", set("audience", "elsewhere.infraweave.test/acme"), "audience"},
		{"an audience without the host", set("audience", "acme"), "audience"},
		{"an audience of a path", set("audience", "0a1b2c3d4e.infraweave.test/acme/dev"), "audience"},
		{"an audience past Entra's 600 characters", func(doc map[string]any) {
			doc["issuer"] = "https://" + strings.Repeat("a", 580) + ".test"
			doc["audience"] = strings.Repeat("a", 580) + ".test/" + strings.Repeat("acme", 5)
		}, "audience"},
		{"an issuer over http", set("issuer", "http://0a1b2c3d4e.infraweave.test"), "issuer"},
		{"an issuer with a trailing slash", set("issuer", "https://0a1b2c3d4e.infraweave.test/"), "issuer"},
		{"an issuer with a wildcard", set("issuer", "https://*.infraweave.test"), "issuer"},
		{"an issuer past Entra's 600 characters", set("issuer", "https://"+strings.Repeat("a", 590)+".test"), "issuer"},
		{"a space with a colon", set("space_id", "fed:stack"), "space_id"},
		{"a space with a wildcard", set("space_id", "*"), "space_id"},
		{"a space that makes a subject past Entra's 600 characters", set("space_id", strings.Repeat("s", 540)), "space_id"},
		{"a subscription that is no GUID", set("subscription_id", "not-a-guid"), "subscription_id"},
		{"a subscription in upper case", set("subscription_id", "00000000-0000-4000-8000-00000000FED0"), "subscription_id"},
		{"a one-time root's identity group", set("resource_group_name", "infraweave-workers-ci-rg"), "resource_group_name"},
		{"a group name ending in a period", set("resource_group_name", "infraweave-workers-lab-rg."), "resource_group_name"},
		{"a group name past Azure's 90 characters", set("resource_group_name", strings.Repeat("g", 91)), "resource_group_name"},
		{"an applier that is neither a service principal nor a user", set("applier_principal_type", "Group"), "applier_principal_type"},
		{"an owner that is not a run's", withOwner("someone"), "ownership"},
		{"an owner past the run owner's 60 characters", withOwner("iw-lab-" + strings.Repeat("a", 61)), "ownership"},
		{"labels of another owner", func(doc map[string]any) {
			doc["ownership"].(map[string]any)["labels"] = map[string]any{"io.infraweave.lab.owner": "iw-lab-other"} //nolint:forcetypeassert // the example's shape
		}, "ownership"},
		{"an expiry that is no time", func(doc map[string]any) {
			doc["ownership"].(map[string]any)["expires_at"] = "tomorrow" //nolint:forcetypeassert // the example's shape
		}, "ownership"},
	}
	r := loadAzure(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := r.Evaluate(inputsOf(t, azureInputs, tt.edit))
			if err == nil || !strings.Contains(err.Error(), "var."+tt.variable) {
				t.Errorf("Evaluate = %v, want var.%s refused", err, tt.variable)
			}
		})
	}
	if _, err := r.Evaluate(inputsOf(t, azureInputs, set("space_id", strings.Repeat("s", 539)))); err != nil {
		t.Errorf("the longest space is refused: %v", err)
	}
}

// Azure's naming rules for what the root names.
var (
	accountName    = regexp.MustCompile(`^[a-z0-9]{3,24}$`)
	identityName   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{2,127}$`)
	credentialName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{2,119}$`)
	containerName  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`)
)

func TestUnitTheAzureNamesFitAzuresLimits(t *testing.T) {
	t.Parallel()
	x := azureExampleOf(t)
	longest := "iw-lab-" + strings.Repeat("a", 60)
	if err := journal.CheckOwner(longest); err != nil {
		t.Fatalf("the longest owner is no run's: %v", err)
	}
	for _, owner := range []string{x.owner, longest} {
		e := evaluate(t, loadAzure(t), inputsOf(t, azureInputs, withOwner(owner), func(doc map[string]any) {
			doc["space_id"] = strings.Repeat("s", 539)
		}))
		// The account name is global: journal.ShortID keeps two owners'
		// apart.
		name := str(t, instance(t, e, "azurerm_storage_account", ""), "name")
		if name != "iwfed"+journal.ShortID(owner) || !accountName.MatchString(name) {
			t.Errorf("the account is %q, want iwfed and the owner's short ID within 24 lowercase letters and digits", name)
		}
		for _, id := range e.Instances("azurerm_user_assigned_identity") {
			if n := str(t, id, "name"); n != owner+"-fed-"+id.Key || !identityName.MatchString(n) {
				t.Errorf("%s is %q (%d characters), outside Azure's 3 to 128", id.Address, n, len(n))
			}
		}
		for _, c := range e.Instances("azurerm_storage_container") {
			if n := str(t, c, "name"); !containerName.MatchString(n) || strings.Contains(n, "--") {
				t.Errorf("the container %q breaks Azure's container naming", n)
			}
		}
		for _, c := range e.Instances("azurerm_federated_identity_credential") {
			if n, sub := str(t, c, "name"), str(t, c, "subject"); !credentialName.MatchString(n) || len(sub) > 600 {
				t.Errorf("%s is named %q with a subject of %d characters, outside Entra's 3 to 120 and 600", c.Address, n, len(sub))
			}
		}
		for _, b := range e.Instances("azurerm_storage_blob") {
			if n := str(t, b, "name"); n == "" || len(n) > 1024 {
				t.Errorf("%s is named %q", b.Address, n)
			}
		}
	}
	// The longest subject is exactly Entra's limit at the longest space.
	e := evaluate(t, loadAzure(t), inputsOf(t, azureInputs, func(doc map[string]any) { doc["space_id"] = strings.Repeat("s", 539) }))
	longestSubject := 0
	for _, c := range e.Instances("azurerm_federated_identity_credential") {
		longestSubject = max(longestSubject, len(str(t, c, "subject")))
	}
	if longestSubject != 600 {
		t.Errorf("the longest subject at the longest space is %d characters, want Entra's 600", longestSubject)
	}
}

// namesIn are the names the root gives what it creates in the group, by
// address.
func namesIn(t *testing.T, e relyingparty.Evaluation) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, typ := range []string{"azurerm_storage_account", "azurerm_user_assigned_identity"} {
		for _, in := range e.Instances(typ) {
			out[in.Address] = str(t, in, "name")
		}
	}
	return out
}

func TestUnitTwoRunsRelyingPartiesShareTheGroupWithoutAName(t *testing.T) {
	t.Parallel()
	a := evaluate(t, loadAzure(t), inputsOf(t, azureInputs))
	b := evaluate(t, loadAzure(t), inputsOf(t, azureInputs, withOwner("iw-lab-fedcba9876543210fedcba9876543210")))
	taken := map[string]string{}
	for address, name := range namesIn(t, a) {
		taken[strings.ToLower(name)] = address
	}
	for address, name := range namesIn(t, b) {
		if other, ok := taken[strings.ToLower(name)]; ok {
			t.Errorf("two runs both name %s and %s %q in the one group", other, address, name)
		}
	}
}

func TestUnitTheAzureInventoryListsEverythingTheReaperDeletes(t *testing.T) {
	t.Parallel()
	x := azureExampleOf(t)
	e := evaluate(t, loadAzure(t), inputsOf(t, azureInputs))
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
	order := (&azure.Provider{}).DeletionOrder()
	listed := map[string]string{}
	for _, entry := range inventory {
		listed[entry.ID] = entry.Kind
		if !slices.Contains(order, strings.ToLower(entry.Kind)) || entry.Scope != "/subscriptions/"+x.subscription || !entry.Owned || entry.Owner != x.owner ||
			entry.Lifecycle != "deployment" {
			t.Errorf("inventory entry %+v: its kind is not one the reaper deletes, or its scope or ownership is wrong", entry)
		}
	}
	want := map[string]string{
		account:                                "Microsoft.Storage/storageAccounts",
		"${azurerm_role_assignment.writer.id}": "Microsoft.Authorization/roleAssignments",
	}
	for _, id := range e.Instances("azurerm_user_assigned_identity") {
		want[ref("azurerm_user_assigned_identity", "token", id.Key, "id")] = "Microsoft.ManagedIdentity/userAssignedIdentities"
	}
	for _, a := range e.Instances("azurerm_role_assignment") {
		if a.Name == "reader" {
			want[ref("azurerm_role_assignment", "reader", a.Key, "id")] = "Microsoft.Authorization/roleAssignments"
		}
	}
	if !maps.Equal(listed, want) || len(inventory) != len(want) {
		t.Errorf("inventory = %v\nwant %v", listed, want)
	}
	// Everything else goes with what holds it: the containers and blobs
	// with the account, and the credentials with their identity.
	if got := loadAzure(t).Resources(); !slices.Equal(slices.Sorted(maps.Keys(got)), []string{
		"azurerm_federated_identity_credential", "azurerm_role_assignment", "azurerm_storage_account", "azurerm_storage_blob",
		"azurerm_storage_container", "azurerm_user_assigned_identity", "data.azurerm_client_config", "data.azurerm_resource_group", "random_id",
	}) {
		t.Errorf("the root's resources are %v; a new kind needs an inventory entry and a reaper deletion", got)
	}
	// A role assignment goes before the account it sits on and the
	// identity it names.
	at := func(kind string) int { return slices.Index(order, kind) }
	assignments := at("microsoft.authorization/roleassignments")
	if assignments > at("microsoft.storage/storageaccounts") || assignments > at("microsoft.managedidentity/userassignedidentities") {
		t.Errorf("the reaper's order %q deletes a role assignment after its account or identity", order)
	}
}

func TestUnitTheAzureResourcesCarryTheOwnersTagsAndExpiryInTheGivenGroup(t *testing.T) {
	t.Parallel()
	x := azureExampleOf(t)
	e := evaluate(t, loadAzure(t), inputsOf(t, azureInputs))
	want := cty.ObjectVal(map[string]cty.Value{
		"io.infraweave.lab.owner":        cty.StringVal(x.owner),
		"io.infraweave.lab.workflow-run": cty.StringVal("4242"),
		"io.infraweave.lab.expires-at":   cty.StringVal("2026-12-16T18:00:00Z"),
	})
	for _, typ := range []string{"azurerm_storage_account", "azurerm_user_assigned_identity"} {
		for _, in := range e.Instances(typ) {
			if got := in.Attributes["tags"]; !got.RawEquals(want) {
				t.Errorf("%s's tags = %#v, want the owner's labels and expiry", in.Address, got)
			}
			if str(t, in, "resource_group_name") != "${data.azurerm_resource_group.federation.name}" ||
				str(t, in, "location") != "${data.azurerm_resource_group.federation.location}" {
				t.Errorf("%s is outside the given group", in.Address)
			}
		}
	}
	if got := str(t, instance(t, e, "data.azurerm_resource_group", ""), "name"); got != x.group {
		t.Errorf("the root reads the group %q, want resource_group_name's %q", got, x.group)
	}
}

// workersIdentity is the root of the CI identity that applies this one,
// and reaperIdentity the root of the reaper's.
const (
	workersIdentity = "test/terraform/cloud/workers-identity/azure"
	reaperIdentity  = "test/terraform/cloud/reaper-identity/azure"
)

// hclFile is a root's file parsed, with its source.
type hclFile struct {
	src  []byte
	body *hclsyntax.Body
}

func parseHCL(t *testing.T, path string) hclFile {
	t.Helper()
	raw, err := repofiles.Read(t, path)
	if err != nil {
		t.Fatal(err)
	}
	f, diags := hclsyntax.ParseConfig(raw, path, hcl.InitialPos)
	if diags.HasErrors() {
		t.Fatal(diags)
	}
	return hclFile{src: raw, body: f.Body.(*hclsyntax.Body)} //nolint:forcetypeassert // hclsyntax always parses to its own body
}

// block is the block of typ whose labels are labels.
func (f hclFile) block(t *testing.T, typ string, labels ...string) *hclsyntax.Body {
	t.Helper()
	for _, b := range f.body.Blocks {
		if b.Type == typ && slices.Equal(b.Labels, labels) {
			return b.Body
		}
	}
	t.Fatalf("no %s %q", typ, labels)
	return nil
}

// local is the locals block that defines name.
func (f hclFile) local(t *testing.T, name string) *hclsyntax.Body {
	t.Helper()
	for _, b := range f.body.Blocks {
		if _, ok := b.Body.Attributes[name]; ok && b.Type == "locals" {
			return b.Body
		}
	}
	t.Fatalf("no local %s", name)
	return nil
}

// text is an attribute's expression as the file writes it.
func (f hclFile) text(t *testing.T, body *hclsyntax.Body, name string) string {
	t.Helper()
	a, ok := body.Attributes[name]
	if !ok {
		t.Fatalf("no attribute %s", name)
	}
	r := a.Expr.Range()
	return string(f.src[r.Start.Byte:r.End.Byte])
}

// literal is an attribute's value where it needs no context.
func (f hclFile) literal(t *testing.T, body *hclsyntax.Body, name string) cty.Value {
	t.Helper()
	v, diags := body.Attributes[name].Expr.Value(nil)
	if diags.HasErrors() {
		t.Fatalf("%s is no literal: %v", name, diags)
	}
	return v
}

func TestUnitTheAzureRelyingPartiesAreTheOnesTheCIIdentityAndTheReaperManage(t *testing.T) {
	t.Parallel()
	x := azureExampleOf(t)
	main, vars := parseHCL(t, workersIdentity+"/main.tf"), parseHCL(t, workersIdentity+"/variables.tf")

	// The group is the worker stages' group the CI identity builds in.
	workers := main.block(t, "resource", "azurerm_resource_group", "workers")
	if got := main.literal(t, workers, "name").AsString(); got != x.group {
		t.Fatalf("the worker stages' group is %q, the example names %q", got, x.group)
	}
	// There it is Contributor, which creates and deletes the account, its
	// containers, the identities and their federated credentials, and Role
	// Based Access Control Administrator, conditioned to assignable_roles
	// and service principals, and nothing at the subscription writes.
	contributor := main.block(t, "resource", "azurerm_role_assignment", "contributor")
	assign := main.block(t, "resource", "azurerm_role_assignment", "assign_roles")
	for name, b := range map[string]*hclsyntax.Body{"Contributor": contributor, "Role Based Access Control Administrator": assign} {
		if main.literal(t, b, "role_definition_name").AsString() != name || main.text(t, b, "scope") != "azurerm_resource_group.workers.id" {
			t.Errorf("the CI identity's %s is not on the worker stages' group", name)
		}
	}
	condition := main.text(t, main.local(t, "assignment_condition"), "assignment_condition")
	for _, want := range []string{"RoleDefinitionId] ForAnyOfAnyValues:GuidEquals", "PrincipalType] ForAnyOfAnyValues:StringEqualsIgnoreCase {'ServicePrincipal'}"} {
		if !strings.Contains(condition, want) {
			t.Errorf("the assignment condition does not hold %s", want)
		}
	}
	if main.text(t, assign, "condition") != "local.assignment_condition" ||
		main.text(t, main.block(t, "data", "azurerm_role_definition", "assignable"), "for_each") != "toset(var.assignable_roles)" {
		t.Error("the CI identity's assignments are not conditioned on assignable_roles")
	}
	defaults := vars.literal(t, vars.block(t, "variable", "assignable_roles"), "default").AsValueSlice()
	assignable := make([]string, 0, len(defaults))
	for _, r := range defaults {
		assignable = append(assignable, r.AsString())
	}

	// Every assignment the root makes is of an assignable role to a service
	// principal, as the CI identity applies it.
	e := evaluate(t, loadAzure(t), inputsOf(t, azureInputs))
	roles := map[string]bool{}
	for _, a := range e.Instances("azurerm_role_assignment") {
		role := str(t, a, "role_definition_name")
		roles[role] = true
		if !slices.Contains(assignable, role) || str(t, a, "principal_type") != "ServicePrincipal" {
			t.Errorf("%s assigns %s to a %s, which the CI identity's condition refuses", a.Address, role, str(t, a, "principal_type"))
		}
		if scope := str(t, a, "scope"); scope != account && !strings.HasPrefix(scope, "${azurerm_storage_container.party[") {
			t.Errorf("%s is assigned on %s, outside the account in the group", a.Address, scope)
		}
	}
	for _, role := range []string{"Storage Blob Data Reader", "Storage Blob Data Contributor"} {
		if !roles[role] || !slices.Contains(assignable, role) {
			t.Errorf("%s is not both assigned by the root and assignable by the CI identity", role)
		}
	}
	// Nothing the root creates sits outside the group: the account and the
	// identities name it, and the rest sit on them.
	for _, in := range slices.Concat(e.Instances("azurerm_storage_account"), e.Instances("azurerm_user_assigned_identity")) {
		if str(t, in, "resource_group_name") != "${data.azurerm_resource_group.federation.name}" {
			t.Errorf("%s is outside the group", in.Address)
		}
	}
	for _, c := range e.Instances("azurerm_federated_identity_credential") {
		if !strings.HasPrefix(str(t, c, "user_assigned_identity_id"), "${azurerm_user_assigned_identity.token[") {
			t.Errorf("%s sits on no identity of the root", c.Address)
		}
	}

	// The reaper's delete role is assignable at every run resource group,
	// which the worker stages' group is, and its kinds cover what the
	// root leaves.
	reaper := parseHCL(t, reaperIdentity+"/main.tf")
	role := reaper.block(t, "resource", "azurerm_role_definition", "reaper")
	if reaper.text(t, role, "assignable_scopes") != "values(local.run_groups)" ||
		reaper.text(t, reaper.block(t, "resource", "azurerm_role_assignment", "reaper"), "for_each") != "local.run_groups" {
		t.Error("the reaper's delete role is not assigned at each run resource group")
	}
	if desc := reaper.literal(t, parseHCL(t, reaperIdentity+"/variables.tf").block(t, "variable", "run_resource_group_names"), "description").
		AsString(); !strings.Contains(
		desc,
		"workers-identity/azure's resource_group_name",
	) {
		t.Errorf("the reaper's run resource groups are %q, which does not name the worker stages' group", desc)
	}
	order := (&azure.Provider{}).DeletionOrder()
	for _, kind := range []string{"microsoft.storage/storageaccounts", "microsoft.managedidentity/userassignedidentities", "microsoft.authorization/roleassignments"} {
		if !slices.Contains(order, kind) {
			t.Errorf("the reaper does not delete %s", kind)
		}
	}
}
