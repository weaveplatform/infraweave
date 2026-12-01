// Package aws is the server's STS client for AWS integrations: Client
// answers the account of the server's own identity with
// sts:GetCallerIdentity, kept after its first success, and assumes a
// customer's role with sts:AssumeRole, passing the external ID, session
// name, duration and session tags the caller chose. STS's AccessDenied,
// a trust policy or its external ID condition refusing the server, is
// *Refused; with no credentials for the server's identity every call is
// ErrNoCredentials and STS is not called. With cloud.aws.identity gcp
// the server's identity is a session of cloud.aws.role_arn, which
// stscreds' web identity role provider assumes with a Google ID token of
// the host's service account for sts.amazonaws.com, from gcpidentity,
// and renews before it expires; STS refusing that token, or the metadata
// server answering none, is *IdentityRefused. Settings.Validate refuses
// an identity it does not know, gcp without a role and a role without
// gcp.
//
// ref: decision 0006 § "AWS external ID and session name"
// ref: decision 0020 § "Hosting on Google Cloud"
//
// # Input and output
//
// Each call is one HTTPS request to STS, or to Settings.STSEndpoint when it
// is set, with credentials from the AWS SDK's default chain, which reads
// the AWS_* environment, the shared config and credentials files, web
// identity, container and EC2 instance credentials, or, with identity gcp,
// from the session the Google ID token opens, which takes one more
// unsigned STS request and one request to the metadata server. A role's call goes to
// the regional endpoint of the input's region, the environment's, or
// us-east-1. Errors name the role and STS's error code, never a
// credential, and nothing is logged.
//
// # Dependencies
//
// It imports aws-sdk-go-v2's config, stscreds and sts, smithy-go for STS's
// error codes, and the domain's gcpidentity. The cloud domain constructs
// it; its tests call the awsfake STS and the identityfake metadata server.
package aws
