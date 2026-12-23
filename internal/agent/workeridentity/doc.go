// Package workeridentity obtains tokens of a worker's own platform
// identity, the identity of the host its launcher runs on, for an
// audience a token exchange names. Sources answers the Source of each
// provider a worker pool may declare: Azure, the managed identity of an
// Azure host, through azidentity's workload identity credential when
// AZURE_FEDERATED_TOKEN_FILE is set, as on AKS, and its managed identity
// credential otherwise, a user-assigned one when AZURE_CLIENT_ID names
// it; Entra ID refuses the token the first obtains as another
// application's client assertion, while AWS and Google Cloud accept it; Google Cloud, an ID token of a Google Cloud host's service account,
// from the metadata server, which GCE_METADATA_HOST may point elsewhere;
// AWS, a JWT of an AWS host's IAM role that AWS's outbound identity
// federation issues through sts:GetWebIdentityToken, signed with the AWS
// SDK's default chain, whose iss is the account's issuer and whose sub
// is the role's ARN; and Kubernetes, the token a cluster projects for the
// service account of the worker's Pod, whose iss is the cluster's OIDC
// issuer and whose sub is system:serviceaccount:<namespace>:<name>.
// Google Cloud reads the metadata server alone, never a credentials file, so
// the identity a token names is always the host's, the one its pool
// declares. A token is never logged, and an error never holds one.
//
// ref: decision 0006 § "Azure integration credentials"
// ref: decision 0006 § "The server's identity across clouds"
//
// # Input and output
//
// Source.Token takes an audience and answers a compact JWT whose aud it
// is: Azure asks its credential for the scope audience/.default, and
// Google Cloud GETs the metadata server's
// instance/service-accounts/default/identity with that audience in the
// full format, and AWS calls STS's GetWebIdentityToken for it, RS256 and
// five minutes, at its regional endpoint or AWS_ENDPOINT_URL_STS.
// Kubernetes reads the file AZURE_FEDERATED_TOKEN_FILE names on every
// call, since the kubelet rotates it, and refuses an audience its token
// does not carry. Each reads the environment its platform sets.
//
// # Dependencies
//
// It imports azidentity and azcore for Azure, the compute metadata
// client for Google Cloud, and the AWS SDK's config and STS client with
// smithy-go for AWS. internal/agent/cloudauth calls it before a phase,
// for an Azure integration that trusts the worker's identity; a later
// caller that needs the worker's Google Cloud identity calls GCP as well.
package workeridentity
