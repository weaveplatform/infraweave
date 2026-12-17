package fake

import (
	"crypto/sha256"
	"encoding/hex"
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

// relyingParties are the fixture root's relying parties, as the real
// roots name them: a granting and a refusing one for each credential
// issuing path, and a granting worker one for each worker pool cloud.
var relyingParties = []relyingParty{
	{"token", "infraweave-issued-oidc-token", "", "granted"},
	{"token-other-space", "infraweave-issued-oidc-token", "", "refused"},
	{"server", "server-assumed-cloud-role", "", "granted"},
	{"server-other-stack", "server-assumed-cloud-role", "", "refused"},
	{"worker-untrusted", "worker-assumed-cloud-role", "", "refused"},
	{"worker-aws", "worker-assumed-cloud-role", "aws", "granted"},
	{"worker-azure", "worker-assumed-cloud-role", "azure", "granted"},
	{"worker-gcp", "worker-assumed-cloud-role", "gcp", "granted"},
}

// grant is how a relying party of cloud grants its principal: directly
// on aws, as its root's IAM policies do, and at run time or never on
// azure and gcp, whose assumed-role relying parties the integration's
// principal is granted by a gherkin step. A token relying party grants
// directly on every cloud.
func grant(cloud string, p relyingParty) string {
	switch {
	case cloud == "aws" || p.path == "infraweave-issued-oidc-token":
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
// fixture root prints on cloud for owner, in the real roots' shape.
func RelyingParties(owner, cloud string) []any {
	parties := make([]any, 0, len(relyingParties))
	for _, p := range relyingParties {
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
