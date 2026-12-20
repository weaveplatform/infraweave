package deployment

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// RelyingParty is one credential federation relying party a
// credential-federation root applied: the cloud it lives in, the
// credential issuing path and, for a worker-assumed party, the worker pool
// cloud whose launchers it trusts; its name and the stack whose runs use
// it; whether a run is expected to be granted or refused and how the
// grant is made; the principal a run is handed; and the value a run that
// is granted reads, by where it lives and its SHA-256, never itself.
type RelyingParty struct {
	Cloud                 string            `json:"cloud"`
	CredentialIssuingPath string            `json:"credentialIssuingPath"`
	WorkerPoolCloud       string            `json:"workerPoolCloud,omitempty"`
	Name                  string            `json:"name"`
	Expect                string            `json:"expect"`
	Grant                 string            `json:"grant"`
	Stack                 string            `json:"stack"`
	Principal             map[string]string `json:"principal"`
	Value                 RelyingPartyValue `json:"value"`
}

// RelyingPartyValue is where a relying party's value lives and the
// SHA-256 of its content, lowercase hex.
type RelyingPartyValue struct {
	Locator string `json:"locator"`
	SHA256  string `json:"sha256"`
}

// Federation names the identifiers of the clouds a run deploys into that
// a step granting a relying party at run time needs; none is a secret.
type Federation struct {
	Azure *FederationAzure `json:"azure,omitempty"`
	GCP   *FederationGCP   `json:"gcp,omitempty"`
}

// FederationAzure is the tenant and subscription the azure relying parties
// live in; the client ID of the Entra principal that owns the
// applications the hosting environment's server creates, which no step
// signs in as; and the client ID of the grant principal, as which a grant
// step consents to an integration's application and assigns it the reader
// role on its relying party, as a customer's administrator does.
type FederationAzure struct {
	TenantID         string `json:"tenantId"`
	SubscriptionID   string `json:"subscriptionId"`
	OperatorClientID string `json:"operatorClientId"`
	GrantClientID    string `json:"grantClientId"`
}

// FederationGCP is the project the gcp relying parties live in.
type FederationGCP struct {
	Project string `json:"project"`
}

// CredentialIssuingPaths are the credential issuing paths a relying party
// proves, as the cloud-credential-federation capability profile's
// dimension names them.
var CredentialIssuingPaths = []string{"infraweave-issued-oidc-token", "server-assumed-cloud-role", "worker-assumed-cloud-role"}

// The expectations and grants a relying party may carry.
const (
	ExpectGranted = "granted"
	ExpectRefused = "refused"

	GrantDirect           = "direct"
	GrantGrantedAtRunTime = "granted-at-run-time"
	GrantNever            = "never"
)

// hex64 is a SHA-256 in lowercase hex.
var hex64 = regexp.MustCompile(`^[0-9a-f]{64}$`)

var (
	expectations = []string{ExpectGranted, ExpectRefused}
	grants       = []string{GrantDirect, GrantGrantedAtRunTime, GrantNever}
)

// optionalSections are the sections a run on platform may carry or leave
// out: a managed cloud run carries the relying parties and the federation
// identifiers only when it proves cloud-credential-federation, and the vcs
// section only in the manifest of one version control provider's phases of
// vcs-provider-integration.
func optionalSections(platform capabilityprofile.Infrastructure) []string {
	if platform == capabilityprofile.InfrastructureManagedCloudPlatform {
		return []string{sectionRelyingParties, sectionFederation, sectionVCS}
	}
	return nil
}

// validateFederation checks the optional relyingParties and federation
// sections keys holds: federation only beside relying parties, and every
// cloud worker installation declaring the identity its launchers sign in
// with, since a worker-assumed relying party trusts nothing else.
func (d *Manifest) validateFederation(keys map[string]json.RawMessage) error {
	_, parties := keys[sectionRelyingParties]
	_, federation := keys[sectionFederation]
	switch {
	case !parties && federation:
		return sectionError(sectionFederation, "present without relyingParties")
	case !parties:
		return nil
	}
	if err := d.validateRelyingParties(); err != nil {
		return err
	}
	for _, h := range d.Workers {
		if slices.Contains(capabilityprofile.WorkerPoolClouds, h.Provider) && h.Identity == nil {
			return sectionError(sectionRelyingParties, h.Provider+" workers declare no launcher identity, which a relying party trusts")
		}
	}
	if f := d.Federation; f != nil {
		if f.Azure == nil && f.GCP == nil ||
			f.Azure != nil && (f.Azure.TenantID == "" || f.Azure.SubscriptionID == "" || f.Azure.OperatorClientID == "" || f.Azure.GrantClientID == "") ||
			f.GCP != nil && f.GCP.Project == "" {
			return sectionError(sectionFederation, "a cloud's identifiers are incomplete")
		}
	}
	return nil
}

// validateRelyingParties holds each relying party to a cloud, a credential
// issuing path and, when named, a worker pool cloud; a name, a stack and a
// principal; an expectation and a grant, where a refused party is never
// granted at run time; and a value with a locator and a SHA-256.
func (d *Manifest) validateRelyingParties() error {
	if len(d.RelyingParties) == 0 {
		return sectionError(sectionRelyingParties, "empty")
	}
	for _, rp := range d.RelyingParties {
		switch {
		case !slices.Contains(capabilityprofile.WorkerPoolClouds, rp.Cloud):
			return sectionError(sectionRelyingParties, "a relying party names no cloud of "+strings.Join(capabilityprofile.WorkerPoolClouds, ", "))
		case !slices.Contains(CredentialIssuingPaths, rp.CredentialIssuingPath):
			return sectionError(sectionRelyingParties, rp.Name+" names no credential issuing path of "+strings.Join(CredentialIssuingPaths, ", "))
		case rp.WorkerPoolCloud != "" && !slices.Contains(capabilityprofile.WorkerPoolClouds, rp.WorkerPoolCloud):
			return sectionError(sectionRelyingParties, rp.Name+" names a worker pool cloud that is none")
		case rp.Name == "" || rp.Stack == "":
			return sectionError(sectionRelyingParties, "a relying party names no name or stack")
		case len(rp.Principal) == 0:
			return sectionError(sectionRelyingParties, rp.Name+" names no principal")
		case !slices.Contains(expectations, rp.Expect):
			return sectionError(sectionRelyingParties, rp.Name+" expects neither granted nor refused")
		case !slices.Contains(grants, rp.Grant):
			return sectionError(sectionRelyingParties, rp.Name+" has a grant other than "+strings.Join(grants, ", "))
		case rp.Expect == ExpectRefused && rp.Grant == GrantGrantedAtRunTime:
			return sectionError(sectionRelyingParties, rp.Name+" is refused and still granted at run time")
		case rp.Value.Locator == "" || !hex64.MatchString(rp.Value.SHA256):
			return sectionError(sectionRelyingParties, rp.Name+" names no value locator or no 64-hex SHA-256")
		}
	}
	return nil
}
