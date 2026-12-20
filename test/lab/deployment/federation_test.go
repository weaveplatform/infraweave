package deployment

import (
	"errors"
	"strings"
	"testing"
)

// relyingParty is one granted aws relying party of the token path, as a
// credential-federation root's output carries it.
func relyingParty() map[string]any {
	return map[string]any{
		"cloud": "aws", "credentialIssuingPath": "infraweave-issued-oidc-token", "name": "token", "expect": "granted",
		"grant": "direct", "stack": "fed-aws-token",
		"principal": map[string]any{"role_arn": "arn:aws:iam::123456789012:role/iw-lab-fed-token"},
		"value":     map[string]any{"locator": "/iw-lab/fed/token", "sha256": strings.Repeat("ab", 32)},
	}
}

// federated is the managed cloud fixture with one relying party and the
// federation identifiers.
func federated(t *testing.T) map[string]any {
	t.Helper()
	m := asMap(t, fixture(t, "manifest-cloud.json"))
	m["relyingParties"] = []any{relyingParty()}
	m["federation"] = map[string]any{
		"azure": map[string]any{
			"tenantId": "33333333-3333-3333-3333-333333333333", "subscriptionId": "22222222-2222-2222-2222-222222222222",
			"operatorClientId": "55555555-5555-5555-5555-555555555555", "grantClientId": "66666666-6666-6666-6666-666666666666",
		},
		"gcp": map[string]any{"project": "iw-lab-federation"},
	}
	return m
}

func TestUnitARelyingPartyNeedsAPrincipalAGrantAndAValueHash(t *testing.T) {
	d, err := Decode(encode(t, federated(t)))
	if err != nil {
		t.Fatal(err)
	}
	parties, err := d.DeployedRelyingParties()
	if err != nil || len(parties) != 1 || parties[0].Value.SHA256 != strings.Repeat("ab", 32) || parties[0].Principal["role_arn"] == "" {
		t.Fatalf("DeployedRelyingParties = %+v, %v", parties, err)
	}
	parties[0].Principal["role_arn"] = "changed"
	federation, err := d.DeployedFederation()
	if err != nil || federation.Azure.OperatorClientID == "" || federation.Azure.GrantClientID == "" || federation.GCP.Project != "iw-lab-federation" {
		t.Fatalf("DeployedFederation = %+v, %v", federation, err)
	}
	federation.Azure.TenantID, federation.GCP.Project = "changed", "changed"
	if d.RelyingParties[0].Principal["role_arn"] == "changed" || d.Federation.Azure.TenantID == "changed" || d.Federation.GCP.Project == "changed" {
		t.Fatal("a caller changed the manifest")
	}
	party := func(m map[string]any) map[string]any { return m["relyingParties"].([]any)[0].(map[string]any) }
	for name, c := range map[string]struct {
		section string
		mutate  func(map[string]any)
	}{
		"no principal":        {"relyingParties", func(m map[string]any) { party(m)["principal"] = map[string]any{} }},
		"no grant":            {"relyingParties", func(m map[string]any) { delete(party(m), "grant") }},
		"another grant":       {"relyingParties", func(m map[string]any) { party(m)["grant"] = "later" }},
		"another expectation": {"relyingParties", func(m map[string]any) { party(m)["expect"] = "maybe" }},
		"refused yet granted": {"relyingParties", func(m map[string]any) { party(m)["expect"], party(m)["grant"] = "refused", "granted-at-run-time" }},
		"short hash":          {"relyingParties", func(m map[string]any) { party(m)["value"].(map[string]any)["sha256"] = "abcd" }},
		"uppercase hash":      {"relyingParties", func(m map[string]any) { party(m)["value"].(map[string]any)["sha256"] = strings.Repeat("AB", 32) }},
		"no locator":          {"relyingParties", func(m map[string]any) { party(m)["value"].(map[string]any)["locator"] = "" }},
		"no stack":            {"relyingParties", func(m map[string]any) { party(m)["stack"] = "" }},
		"a null stack":        {"relyingParties", func(m map[string]any) { party(m)["stack"] = nil }},
		"another cloud":       {"relyingParties", func(m map[string]any) { party(m)["cloud"] = "mars" }},
		"another path":        {"relyingParties", func(m map[string]any) { party(m)["credentialIssuingPath"] = "static-key" }},
		"another pool cloud":  {"relyingParties", func(m map[string]any) { party(m)["workerPoolCloud"] = "mars" }},
		"unknown key":         {"relyingParties", func(m map[string]any) { party(m)["secret"] = "value" }},
		"empty":               {"relyingParties", func(m map[string]any) { m["relyingParties"] = []any{} }},
		"federation alone":    {"federation", func(m map[string]any) { delete(m, "relyingParties") }},
		"empty federation":    {"federation", func(m map[string]any) { m["federation"] = map[string]any{} }},
		"no operator client ID": {"federation", func(m map[string]any) {
			delete(m["federation"].(map[string]any)["azure"].(map[string]any), "operatorClientId")
		}},
		"no grant client ID": {"federation", func(m map[string]any) {
			delete(m["federation"].(map[string]any)["azure"].(map[string]any), "grantClientId")
		}},
		"no project": {"federation", func(m map[string]any) { m["federation"].(map[string]any)["gcp"] = map[string]any{"project": ""} }},
	} {
		t.Run(name, func(t *testing.T) {
			m := federated(t)
			c.mutate(m)
			refuses(t, encode(t, m), c.section)
		})
	}
	// A refused party may still be granted directly or never; a granted
	// one at run time.
	m := federated(t)
	refused, late := relyingParty(), relyingParty()
	refused["expect"], refused["grant"], refused["workerPoolCloud"] = "refused", "never", "gcp"
	late["grant"] = "granted-at-run-time"
	m["relyingParties"] = []any{relyingParty(), refused, late}
	delete(m, "federation")
	if _, err := Decode(encode(t, m)); err != nil {
		t.Fatalf("relying parties of every allowed expectation and grant: %v", err)
	}
	for _, name := range []string{"manifest-services.json", "manifest-vcs.json"} {
		m := asMap(t, fixture(t, name))
		m["relyingParties"] = []any{relyingParty()}
		refuses(t, encode(t, m), "relyingParties")
	}
	if _, err := fixture(t, "manifest-cloud.json").DeployedRelyingParties(); !errors.Is(err, ErrManifest) {
		t.Errorf("DeployedRelyingParties without the section = %v", err)
	}
	var none *Manifest
	if _, err := none.DeployedFederation(); !errors.Is(err, ErrManifest) {
		t.Errorf("DeployedFederation without a manifest = %v", err)
	}
}

func TestUnitRelyingPartiesNeedEveryPoolsLauncherIdentity(t *testing.T) {
	for i, cloud := range []string{"aws", "azure", "gcp"} {
		m := federated(t)
		delete(m["workers"].([]any)[i].(map[string]any), "identity")
		_, err := Decode(encode(t, m))
		if !errors.Is(err, ErrManifest) || !strings.Contains(err.Error(), "relyingParties: "+cloud+" workers declare no launcher identity") {
			t.Errorf("relying parties beside %s workers without an identity: %v", cloud, err)
		}
	}
	m := asMap(t, fixture(t, "manifest-cloud.json"))
	delete(m["workers"].([]any)[0].(map[string]any), "identity")
	if _, err := Decode(encode(t, m)); err != nil {
		t.Errorf("a run without relying parties needs no launcher identity: %v", err)
	}
}
