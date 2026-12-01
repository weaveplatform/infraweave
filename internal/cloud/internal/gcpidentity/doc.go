// Package gcpidentity signs the server in to AWS and to Entra ID with
// the Google service account its host attaches, when it runs on Google
// Cloud: Cloud Run, Compute Engine, or GKE with its Kubernetes service
// account bound to an IAM service account. Metadata answers that
// account's Google-signed OIDC ID tokens, whose iss is
// https://accounts.google.com, whose sub and azp are the account's
// unique ID and whose aud is the audience asked for. AWS asks a token
// for AWSAudience and Entra ID for EntraAudience, never a shared value,
// so a token one cloud receives cannot be replayed at the other.
// Retriever is a token for stscreds' web identity role provider, which
// assumes the installation's own AWS role with it; Assertion is a token
// for azidentity's client assertion credential, which signs in as the
// operator's Entra application with it. Metadata reads the metadata
// server alone, never a key file, so the identity is always the host's.
// A token is never logged, and an error never holds one.
//
// ref: decision 0020 § "Hosting on Google Cloud"
//
// # Input and output
//
// Token GETs the metadata server's
// instance/service-accounts/default/identity with the audience and the
// full format, at GCE_METADATA_HOST when that names one, and answers the
// compact JWT.
//
// # Dependencies
//
// It imports the compute metadata client. The domain's aws and azure
// packages call it when cloud.aws.identity or cloud.azure.identity is
// gcp; its tests call the identityfake metadata server.
package gcpidentity
