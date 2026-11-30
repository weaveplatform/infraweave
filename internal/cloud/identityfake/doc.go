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
// oid, and a service account's ID token its unique ID as sub, each with
// the audience the request asks for. It records every call, after
// answering it, with the platform, the audience, the answer's status and
// the token it issued, and FailNext makes a platform's next requests
// answer a server error. A test reads tokens through Calls to compare a
// run's digest of the token it received with the one issued.
//
// # Input and output
//
// It serves GET /azure/.well-known/openid-configuration and
// /azure/jwks, GET /azure/msi/token with api-version 2019-08-01 and a
// resource, and X-IDENTITY-HEADER as the header the fake was given,
// answering 401 without it and the token as JSON; and GET
// /google/.well-known/openid-configuration and /google/jwks, and GET
// /computeMetadata/v1/instance/service-accounts/default/identity with an
// audience and Metadata-Flavor: Google, answering 403 without the header
// and the token as text. Azure's issuer is the fake's URL followed by
// /azure, and Google's by /google.
//
// # Dependencies
//
// It imports chi, and the cloud domain's federationtest for its keys and
// signatures. internal/agent/cloudauth's and workeridentity's tests, and
// the acceptance suite, construct it.
package identityfake
