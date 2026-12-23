package provider

import (
	"errors"
	"fmt"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// The clouds a relying party may live in, as their adapters' IDs name
// them.
const (
	CloudAWS   = "aws"
	CloudAzure = "azure"
	CloudGCP   = "gcp"
)

// GCPFederationProjectNumberKey is the gcp identifier that names the
// number of the project the credential federation relying parties live
// in; the gcp adapter's identifier keys carry it under this name.
const GCPFederationProjectNumberKey = "federation_project_number"

// AzureLauncherTokenAudience is the audience an Azure managed identity's
// token is requested for when a launcher on AKS presents it to a Google
// workload identity provider: Entra issues a managed identity's token only
// for a resource, and this is the identifier URI of the token exchange
// application every tenant knows. An integration that proves the path sets
// it as its token audience; the token itself carries
// AzureLauncherTokenAudienceClaim.
const AzureLauncherTokenAudience = "api://AzureADTokenExchange" //nolint:gosec // an audience URI, no credential

// AzureLauncherTokenAudienceClaim is the aud of the token Entra issues for
// AzureLauncherTokenAudience: a v2.0 token names the application by its ID,
// never by the URI it is requested by. The ID is Microsoft's, public and
// the same in every tenant. A gcp relying party's worker provider for an
// azure pool allows exactly this audience.
// ref: https://learn.microsoft.com/en-us/entra/identity-platform/access-token-claims-reference § "Payload claims"
const AzureLauncherTokenAudienceClaim = "fb60f99c-7a34-4190-8149-302f77469936" //nolint:gosec // a public application ID, no credential

// gcpWorkerAudience is the audience the product's worker exchange presents
// a launcher's token for on EKS and GKE: "https:" before Google's
// //iam.googleapis.com/ name of the workload identity provider, which is
// the provider's default audience. The pool and provider IDs are those the
// gcp relying-party root creates for owner: iwfed-<short ID> and
// worker-<pool cloud>.
func gcpWorkerAudience(projectNumber, owner, poolCloud string) string {
	return fmt.Sprintf("https://iam.googleapis.com/projects/%s/locations/global/workloadIdentityPools/iwfed-%s/providers/worker-%s",
		projectNumber, journal.ShortID(owner), poolCloud)
}

// ErrNoPrincipal is returned when a relying party's caller cannot be
// named: a value it needs is missing, or the relying party takes no such
// caller. The error names the missing value, never an empty principal.
var ErrNoPrincipal = errors.New("no principal for the relying party")

// ErrNoAuditSource is returned by AuditRecords of a cloud whose relying
// parties leave no audit record a run can be matched to; their proof rests
// on the value hash alone.
var ErrNoAuditSource = errors.New("the cloud keeps no audit record of a relying party's use")

// TrustedPrincipal is who a relying party in a target cloud trusts a
// caller as: the AWS principal ARN its role trusts, or the issuer, subject
// and audience of the token a workload identity provider admits. Audience
// is what the token is requested for and TokenAudience the aud it carries.
// Only the fields the target cloud reads are set.
type TrustedPrincipal struct {
	ARN, Issuer, Subject, Audience, TokenAudience string
}

// Target is the cloud a relying party lives in and that cloud's
// identifiers.
type Target struct {
	Cloud       string
	Identifiers Identifiers
}

// AuditRecord is one record a cloud keeps of a run using a relying party:
// the run it is matched to, the event or method it records, the principal
// it names, the role assumed or the caller that used the relying party,
// and when.
type AuditRecord struct {
	Run, Event, Principal string
	Time                  time.Time
}

// ServerPrincipalOf is the principal the server of the hosting deployment
// d presents to targetCloud's relying parties. Only aws's relying parties
// name the server, by the role its sessions come from; the others trust
// the integration's application or service account, which a run creates.
func ServerPrincipalOf(d Deployment, targetCloud string) (TrustedPrincipal, error) {
	if targetCloud != CloudAWS {
		return TrustedPrincipal{}, fmt.Errorf("%w: %s relying parties take no server principal", ErrNoPrincipal, targetCloud)
	}
	if d.ServerPrincipalARN == "" {
		return TrustedPrincipal{}, fmt.Errorf("%w: the deployment names no server principal ARN for aws", ErrNoPrincipal)
	}
	return TrustedPrincipal{ARN: d.ServerPrincipalARN}, nil
}

// WorkerPrincipalOf is the principal the launchers of the worker
// installation w present to target's relying parties: from the identity
// its pools declare, the role they assume into aws, and the issuer,
// subject and audience of the token they present to gcp and azure. The
// gcp audience is the one the product's worker exchange requests the
// token for: the target's worker provider for w's cloud, or
// AzureLauncherTokenAudience for a pool on azure.
func WorkerPrincipalOf(w deployment.WorkerHosting, target Target) (TrustedPrincipal, error) {
	id := w.Identity
	if id == nil {
		return TrustedPrincipal{}, fmt.Errorf("%w: the %s worker pools declare no identity", ErrNoPrincipal, w.Provider)
	}
	switch target.Cloud {
	case CloudAWS:
		if id.AWSPrincipalARN == "" {
			return TrustedPrincipal{}, fmt.Errorf("%w: the %s worker identity names no awsPrincipalArn", ErrNoPrincipal, w.Provider)
		}
		return TrustedPrincipal{ARN: id.AWSPrincipalARN, Issuer: id.Issuer, Subject: id.Subject}, nil
	case CloudGCP:
		audience, claim := AzureLauncherTokenAudience, AzureLauncherTokenAudienceClaim
		if w.Provider != CloudAzure {
			number := target.Identifiers[GCPFederationProjectNumberKey]
			if number == "" {
				return TrustedPrincipal{}, fmt.Errorf("%w: the gcp identifiers name no %s", ErrNoPrincipal, GCPFederationProjectNumberKey)
			}
			audience = gcpWorkerAudience(number, w.Owner, w.Provider)
			claim = audience
		}
		if id.Issuer == "" || id.Subject == "" {
			return TrustedPrincipal{}, fmt.Errorf("%w: the %s worker identity names no issuer or subject", ErrNoPrincipal, w.Provider)
		}
		return TrustedPrincipal{Issuer: id.Issuer, Subject: id.Subject, Audience: audience, TokenAudience: claim}, nil
	case CloudAzure:
		if id.Issuer == "" || id.Subject == "" {
			return TrustedPrincipal{}, fmt.Errorf("%w: the %s worker identity names no issuer or subject", ErrNoPrincipal, w.Provider)
		}
		return TrustedPrincipal{Issuer: id.Issuer, Subject: id.Subject}, nil
	}
	return TrustedPrincipal{}, fmt.Errorf("%w: %q is no cloud of a relying party", ErrNoPrincipal, target.Cloud)
}

// RelyingPartyRoot is what a cloud adds whose credential federation
// relying-party root names where its relying parties live: the root's
// variables that come from the cloud's identifiers, such as its region,
// subscription or federation project. A missing identifier is an error
// naming its key, never an empty variable.
type RelyingPartyRoot interface {
	RelyingPartyVariables(ids Identifiers) (map[string]any, error)
}
