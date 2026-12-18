package fake

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
)

// KindRelyingParties is the record the credential federation fixture
// root keeps in its target cloud for every relying party it prints.
const KindRelyingParties = "relying-parties"

// relyingParty is one relying party the credential federation fixture
// root prints: its name, the credential issuing path and worker pool
// cloud it proves, and whether a run is granted or refused.
type relyingParty struct {
	name, path, pool, expect string
}

// tokenParties are each cloud's relying parties of the
// infraweave-issued-oidc-token path, as its real root names them: on gcp
// one granting party reads as an impersonated service account and one
// with the federated token itself, and azure's refusing one trusts
// another stack where the others' trust another space. A cloud with no
// root of its own takes aws's.
var tokenParties = map[string][]relyingParty{
	"aws": {
		{"token", "infraweave-issued-oidc-token", "", "granted"},
		{"token-other-space", "infraweave-issued-oidc-token", "", "refused"},
	},
	"azure": {
		{"token", "infraweave-issued-oidc-token", "", "granted"},
		{"token-other-stack", "infraweave-issued-oidc-token", "", "refused"},
	},
	"gcp": {
		{"token-impersonated", "infraweave-issued-oidc-token", "", "granted"},
		{"token-direct", "infraweave-issued-oidc-token", "", "granted"},
		{"token-other-space", "infraweave-issued-oidc-token", "", "refused"},
	},
}

// refusals are the names of each cloud's refusing relying parties of the
// server-assumed and worker-assumed paths, as its real root names them:
// an aws role trusts another stack or no launcher, an azure container is
// never granted, and a gcp bucket is never granted or a provider trusts
// no launcher. A cloud with no root of its own takes aws's.
var refusals = map[string][2]string{
	"aws":   {"server-other-stack", "worker-untrusted"},
	"azure": {"server-ungranted", "worker-ungranted"},
	"gcp":   {"server-ungranted", "worker-untrusted"},
}

// relyingParties are the fixture root's relying parties of the assumed-role
// paths: a granting and a refusing one for the server-assumed path, and
// a refusing worker one and a granting one for each worker pool cloud;
// the refusing ones take their cloud's names from refusals.
var relyingParties = []relyingParty{
	{"server", "server-assumed-cloud-role", "", "granted"},
	{"server-refused", "server-assumed-cloud-role", "", "refused"},
	{"worker-refused", "worker-assumed-cloud-role", "", "refused"},
	{"worker-aws", "worker-assumed-cloud-role", "aws", "granted"},
	{"worker-azure", "worker-assumed-cloud-role", "azure", "granted"},
	{"worker-gcp", "worker-assumed-cloud-role", "gcp", "granted"},
}

// grant is how a relying party of cloud grants its principal, as its
// real root does: directly on aws, as its IAM policies do, and on gcp's
// worker path, whose service accounts the launchers impersonate; at run
// time or never on azure and on gcp's server path, whose integration's
// principal a gherkin step grants. A token relying party grants directly
// on every cloud.
func grant(cloud string, p relyingParty) string {
	switch {
	case cloud == "aws" || p.path == "infraweave-issued-oidc-token" || cloud == "gcp" && p.path == "worker-assumed-cloud-role":
		return "direct"
	case p.expect == "granted":
		return "granted-at-run-time"
	}
	return "never"
}

// ValueSHA256 is the hash of the value the relying party name of cloud
// holds for owner, which the fixture root prints and its .tf twin
// computes the same way.
func ValueSHA256(owner, cloud, name string) string {
	sum := sha256.Sum256([]byte(owner + "/" + cloud + "/" + name))
	return hex.EncodeToString(sum[:])
}

// RelyingParties is the relying_parties output the credential federation
// fixture root prints on cloud for owner, in the real roots' shape and
// with their names.
func RelyingParties(owner, cloud string) []any {
	parties := make([]any, 0, len(tokenParties["gcp"])+len(relyingParties))
	token, ok := tokenParties[cloud]
	if !ok {
		token = tokenParties["aws"]
	}
	refused, ok := refusals[cloud]
	if !ok {
		refused = refusals["aws"]
	}
	for _, p := range slices.Concat(token, relyingParties) {
		switch p.name {
		case "server-refused":
			p.name = refused[0]
		case "worker-refused":
			p.name = refused[1]
		}
		var pool any
		if p.pool != "" {
			pool = p.pool
		}
		parties = append(parties, map[string]any{
			"cloud": cloud, "credential_issuing_path": p.path, "worker_pool_cloud": pool, "name": p.name,
			"expect": p.expect, "grant": grant(cloud, p), "stack": "fed-" + cloud + "-" + p.name,
			"principal": map[string]any{"role_arn": "fake:" + cloud + ":" + owner + ":" + p.name},
			"value":     map[string]any{"locator": "fake://" + cloud + "/" + p.name, "sha256": ValueSHA256(owner, cloud, p.name)},
		})
	}
	return parties
}

// applyCredentialFederation is the record of the relying parties in the
// target cloud's directory and the relying_parties and inventory
// outputs of the real roots' shapes.
func applyCredentialFederation(v variables) applied {
	owner := v.Ownership.Owner
	r := Record{Kind: KindRelyingParties, ID: "relying-parties/" + owner, Scope: "region", Labels: v.labels()}
	return applied{Address: "terraform_data.relying_parties", Record: r, Outputs: map[string]any{
		"relying_parties": RelyingParties(owner, v.TargetCloud),
		"inventory":       inventory(r, owner, "deployment"),
	}}
}
