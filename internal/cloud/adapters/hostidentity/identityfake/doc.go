// Package identityfake is the platform identity endpoints of a worker's
// host for tests: an Azure managed identity's token endpoint, in the form
// App Service and Container Apps serve it, which azidentity's managed
// identity credential calls when IDENTITY_ENDPOINT and IDENTITY_HEADER
// name it, and a Google Cloud metadata server's identity endpoint, which
// the compute metadata client calls when GCE_METADATA_HOST names it. Each
// platform is an OpenID Provider of its own, under its own path, whose
// discovery document and JWKS verify the tokens it issues, so Entra ID's
// fake matches a federated identity credential to a token as Entra does.
// A managed identity's token names the identity's object ID as sub and
// oid, AzureTenant as tid and AzureClientID as azp, as every v2.0 token of
// Entra ID names its client, under an issuer of Entra ID's v2.0 form,
// and a service account's ID token its unique ID as sub, each with the
// audience the request asks for. A Kubernetes cluster has no endpoint a
// worker asks: Project answers the token it projects for a service
// account, for ProjectedAudience, under an issuer with a trailing slash,
// as AKS writes it. The servers' tests host them on Azure
// with it too, where AWS STS's fake trusts its Azure issuer as an IAM
// OIDC provider. It records every call, after
// answering it, with the platform, the audience, the answer's status and
// the token it issued, and FailNext makes a platform's next requests
// answer a server error. A test reads tokens through Calls to compare a
// run's digest of the token it received with the one issued.
//
// # Input and output
//
// It serves GET /azure/{AzureTenant}/v2.0/.well-known/openid-configuration
// and /azure/{AzureTenant}/v2.0/jwks, GET /azure/msi/token with
// api-version 2019-08-01 and a
// resource, and X-IDENTITY-HEADER as the header the fake was given,
// answering 401 without it and the token as JSON; and GET
// /gcp/.well-known/openid-configuration and /gcp/jwks, and GET
// /computeMetadata/v1/instance/service-accounts/default/identity with an
// audience and Metadata-Flavor: Google, answering 403 without the header
// and the token as text, and GET
// /computeMetadata/v1/instance/service-accounts/default/token, answering
// the default service account's access token, the one AccessToken names,
// as JSON, and recording the scopes asked for as the call's audience. Azure's issuer is the fake's URL followed by
// /azure/{AzureTenant}/v2.0, Google's by /gcp, and the cluster's by
// /kubernetes/, whose discovery document and JWKS it serves too.
//
// # Dependencies
//
// It imports chi, and the cloud domain's federationtest for its keys and
// signatures. internal/agent/cloudauth's and workeridentity's tests, the
// cloud domain's hostidentity, aws and azure tests, and the acceptance
// suite construct it.
package identityfake
