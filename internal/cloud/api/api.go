package api

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// Scope is the side of a stack's attachments a run's phase reads its
// credentials from: ScopeRead for planning phases and proposed runs,
// ScopeWrite for applying, tasks, destroy runs and module test runs.
//
// ref: decision 0006 "AWS external ID and session name"
type Scope string

const (
	ScopeRead  Scope = "read"
	ScopeWrite Scope = "write"
)

// PhaseRequest names the phase a run asks credentials for: the account,
// the stack or, for a module's run, the Module in its place, the run and
// the side of the attachments. A request names exactly one of Stack and
// Module.
type PhaseRequest struct {
	Account kernel.AccountID
	Stack   kernel.ULID
	Module  *kernel.ULID
	Run     kernel.ULID
	Scope   Scope
}

// Variable is an environment variable a phase receives; Secret marks one
// the run's log masks.
type Variable struct {
	Name, Value string
	Secret      bool
}

// AssumeWith is the credential a private worker assumes an integration's
// role with: AssumeWithWorkerCredentials, the worker's own AWS identity,
// through sts:AssumeRole with the external ID, or AssumeWithRunToken, the
// run's OIDC federation token, through sts:AssumeRoleWithWebIdentity,
// which takes no external ID.
//
// ref: decision 0006 "AWS external ID and session name"
type AssumeWith string

const (
	AssumeWithWorkerCredentials AssumeWith = "WORKER_CREDENTIALS" //nolint:gosec // a mode, not a credential
	AssumeWithRunToken          AssumeWith = "RUN_TOKEN"
)

// Assumption is a role a private worker assumes for a phase: the
// integration's ID and name, the credential it assumes the role with, the
// role, the external ID and RoleSessionName it passes, the session's
// duration in seconds, the region whose STS endpoint it calls, empty for
// the worker's default, and the session tags, empty unless the
// integration tags its sessions. None of it is a secret.
//
// ref: decision 0013 § "Delivery to runs"
type Assumption struct {
	Integration     kernel.ULID
	IntegrationName string
	AssumeWith      AssumeWith
	RoleARN         string
	ExternalID      string
	SessionName     string
	DurationSeconds int32
	Region          string
	Tags            map[string]string
}

// IdentityProvider is where a worker obtains its own platform identity's
// token for an AzureExchange or a GCPExchange, as its pool declares: the managed identity
// of its Azure host, a Google Cloud host's service account, an AWS
// host's IAM role, or the Kubernetes service account of its Pod.
type IdentityProvider string

const (
	IdentityAzureManaged             IdentityProvider = "AZURE_MANAGED_IDENTITY"
	IdentityGCPServiceAccount        IdentityProvider = "GCP_SERVICE_ACCOUNT"
	IdentityAWSRole                  IdentityProvider = "AWS_IAM_ROLE"
	IdentityKubernetesServiceAccount IdentityProvider = "KUBERNETES_SERVICE_ACCOUNT"
)

// AzureExchange is the Entra token exchange a private worker makes for a
// phase, for an Azure integration that trusts the worker's own identity:
// the integration's ID and name, the customer's tenant, the application
// ID of the integration's Entra application, and where the worker obtains
// its identity's token. The worker hands the run that token in
// ARMOIDCToken once Entra accepts it. None of it is a secret.
//
// ref: decision 0006 § "Azure integration credentials"
type AzureExchange struct {
	Integration     kernel.ULID
	IntegrationName string
	TenantID        string
	ClientID        string
	Provider        IdentityProvider
}

// GCPExchange is the Google Cloud token exchange a private worker makes
// for a phase, for a Google Cloud integration whose tokens the worker
// generates: the stack's ID and the integration's name, which a failure
// names; Audience, the workload identity provider's audience at Google's
// Security Token Service, //iam.googleapis.com/ and the provider's full
// resource name; the customer's ServiceAccount it impersonates with
// Scopes for LifetimeSeconds; TokenAudience, the audience an
// AZURE_MANAGED_IDENTITY pool's identity token is requested for, or a
// KUBERNETES_SERVICE_ACCOUNT pool's is projected for; and the
// Provider the worker's identity token comes from. The worker hands the
// run the access token in GCPAccessToken. None of it is a secret.
//
// ref: decision 0006 § "Google Cloud integration credentials"
type GCPExchange struct {
	Integration     kernel.ULID
	IntegrationName string
	Audience        string
	ServiceAccount  string
	Scopes          []string
	LifetimeSeconds int32
	TokenAudience   string
	Provider        IdentityProvider
}

// Phase is what a phase receives of the stack's cloud integrations: the
// Environment its credentials are handed over in when the server assumes
// the role, or the WorkerAssumptions its private worker makes when the
// integration assumes its role there, the AzureExchange its private
// worker makes for an Azure integration that trusts the worker's
// identity, and the GCPExchange it makes for a Google Cloud integration
// whose tokens it generates; each empty when nothing serves the phase.
type Phase struct {
	Environment       []Variable
	WorkerAssumptions []Assumption
	AzureExchange     *AzureExchange
	GCPExchange       *GCPExchange
}

// The computed environment variables a phase receives the AWS credentials
// the server assumes in. AWS_SECURITY_TOKEN repeats AWS_SESSION_TOKEN for
// tools that read the older name.
//
// ref: report 12 § "2.1 Behaviour"
const (
	AWSAccessKeyID     = "AWS_ACCESS_KEY_ID"
	AWSSecretAccessKey = "AWS_SECRET_ACCESS_KEY" //nolint:gosec // an environment variable's name, not a credential
	AWSSecurityToken   = "AWS_SECURITY_TOKEN"    //nolint:gosec // as above
	AWSSessionToken    = "AWS_SESSION_TOKEN"     //nolint:gosec // as above
)

// AWSVariables are the computed AWS credential variables, by name.
func AWSVariables() []string {
	return []string{AWSAccessKeyID, AWSSecretAccessKey, AWSSecurityToken, AWSSessionToken}
}

// GCPAccessToken is the computed environment variable a phase
// receives the access token of its stack's Google Cloud integration's
// service account in, which Google's Terraform provider reads.
//
// ref: report 12 § "5. GCP service-account integration (deprecated)"
const GCPAccessToken = "GOOGLE_OAUTH_ACCESS_TOKEN" //nolint:gosec // an environment variable's name, not a credential

// GCPVariables are the computed Google Cloud credential variables, by
// name.
func GCPVariables() []string { return []string{GCPAccessToken} }

// The computed environment variables a phase receives an Azure
// integration's credentials in, as the azurerm provider and the Azure CLI
// read them. ARMClientSecret is a client secret integration's; ARMUseOIDC
// and ARMOIDCTokenFilePath a federated credential integration's, whose
// runs present their own OIDC federation token to Entra ID; ARMUseOIDC and
// ARMOIDCToken a worker identity integration's, whose runs present the
// token of their worker's identity, which the worker sets.
//
// ref: report 12 § "3.1 Behaviour"
const (
	ARMClientID          = "ARM_CLIENT_ID"
	ARMTenantID          = "ARM_TENANT_ID"
	ARMClientSecret      = "ARM_CLIENT_SECRET" //nolint:gosec // an environment variable's name, not a credential
	ARMSubscriptionID    = "ARM_SUBSCRIPTION_ID"
	ARMUseOIDC           = "ARM_USE_OIDC"
	ARMOIDCTokenFilePath = "ARM_OIDC_TOKEN_FILE_PATH" //nolint:gosec // an environment variable's name, not a credential
	ARMOIDCToken         = "ARM_OIDC_TOKEN"           //nolint:gosec // as above
)

// OIDCTokenPath is where a run's container reads its OIDC federation
// token: the runner's workspace mount, /mnt/workspace, and the token
// file's name there, infraweave.oidc, which the agent's workspace package
// names too.
//
// ref: decision 0006 § "OIDC federation token"
const OIDCTokenPath = "/mnt/workspace/infraweave.oidc" //nolint:gosec // a file's path, not a credential

// Credentials is the port the runs domain reads a phase's cloud
// credentials through. The cloud domain is constructed after runs, so
// internal/app binds its implementation into runs after construction, a
// back edge that adds no import. ForPhase answers a *kernel.Invalid
// naming the integration when STS refuses or fails the assumption, or an
// Azure integration holds no client secret, which fails the run in
// preparation.
//
// ref: decision 0004
type Credentials interface {
	ForPhase(ctx context.Context, r PhaseRequest) (Phase, error)
}

// The kinds of cloud principal an installation creates and Principals
// lists: an Entra application the operator application owns, and a
// service account of the installation's Google Cloud project whose ID
// starts iw-. AWS has none, since the installation assumes roles its
// customers create.
const (
	PrincipalEntraApplication  = "entra-application"
	PrincipalGCPServiceAccount = "gcp-service-account"
)

// Principal is a cloud principal the installation created: its Kind,
// the ID the cloud deletes it by, an Entra application's object ID or a
// service account's email, and its display Name.
type Principal struct {
	Kind, ID, Name string
}

// Principals are the cloud principals the installation created that are
// still there, which only a deletion that failed half-way leaves once
// every integration is deleted. List reads every page of the operator
// application's owned applications and of the project's iw- service
// accounts; an unconfigured cloud lists none. Delete deletes one with the
// call the integration deletions make, and one already gone is deleted.
//
// ref: decision 0020 § "Installation identities"
type Principals interface {
	List(ctx context.Context) ([]Principal, error)
	Delete(ctx context.Context, p Principal) error
}
