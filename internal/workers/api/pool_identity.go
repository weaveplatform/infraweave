package api

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// IdentityProvider is where a private pool's workers obtain their own
// platform identity's token: IdentityAzureManaged from the managed
// identity of their Azure host, IdentityGCPServiceAccount an ID token of
// their Google Cloud host's service account from its metadata server,
// IdentityAWSRole a token of their AWS host's IAM role from
// sts:GetWebIdentityToken, and IdentityKubernetesServiceAccount the token
// their cluster projects for the worker's service account.
type IdentityProvider string

const (
	IdentityAzureManaged             IdentityProvider = "AZURE_MANAGED_IDENTITY"
	IdentityGCPServiceAccount        IdentityProvider = "GCP_SERVICE_ACCOUNT"
	IdentityAWSRole                  IdentityProvider = "AWS_IAM_ROLE"
	IdentityKubernetesServiceAccount IdentityProvider = "KUBERNETES_SERVICE_ACCOUNT"
)

// WorkerIdentity is the platform identity a private pool declares its
// workers hold: the provider their tokens come from, and the iss and sub
// of those tokens, which a federated identity credential trusts.
type WorkerIdentity struct {
	Provider IdentityProvider
	Issuer   string
	Subject  string
}

// PoolIdentity is a private pool's name and the identity it declares,
// nil when it declares none.
type PoolIdentity struct {
	ID       kernel.ULID
	Name     string
	Identity *WorkerIdentity
}

// PoolIdentities reads the identities an account's private pools declare.
type PoolIdentities interface {
	// PoolIdentities answers acct's pools of ids, by ID; a pool the
	// account lacks is absent.
	PoolIdentities(ctx context.Context, acct kernel.AccountID, ids []kernel.ULID) (map[kernel.ULID]PoolIdentity, error)
}

// AzureExchange is the Entra token exchange a run's worker makes for a
// phase, for an Azure integration that trusts the worker's own identity:
// the integration's ID and name, the customer's tenant, the application
// ID of the integration's Entra application, and the provider the
// worker's pool declares its identity's token comes from. None of it is
// a secret.
type AzureExchange struct {
	Integration     kernel.ULID
	IntegrationName string
	TenantID        string
	ClientID        string
	Provider        IdentityProvider
}

// GCPExchange is the Google Cloud token exchange a run's worker makes
// for a phase, for a Google Cloud integration whose tokens the worker
// generates: the stack's ID and the integration's name, the workload
// identity provider's audience, the customer's service account, the
// token's scopes and lifetime, the audience an Azure managed identity's
// token is requested for, and the provider the worker's pool declares
// its identity's token comes from. None of it is a secret.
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
