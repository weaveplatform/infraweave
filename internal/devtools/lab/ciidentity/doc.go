// Package ciidentity reads GitHub Actions' OpenID Connect token endpoint,
// from which a cloud run's credentials are issued and renewed. FromEnviron
// finds the endpoint a job with permissions: id-token: write carries, and
// returns ErrNoTokenEndpoint anywhere else; Token asks it for a token of
// one audience; WriteFile replaces a token file atomically, readable by
// its owner alone, for a cloud SDK that reads its web identity token from
// a file.
//
// SignIn signs a child process in as one Identity of a capability profile
// file: it asks for a token of the identity's cloud's audience, writes it
// to a file, and returns the variables that point that cloud's SDK at it.
// On AWS they are AWS_WEB_IDENTITY_TOKEN_FILE (aws.jwt, audience
// sts.amazonaws.com), AWS_ROLE_ARN, AWS_REGION and AWS_ROLE_SESSION_NAME
// infraweave-lab-<identity>; on Azure AZURE_FEDERATED_TOKEN_FILE
// (azure.jwt, audience api://AzureADTokenExchange), AZURE_CLIENT_ID,
// AZURE_TENANT_ID, AZURE_SUBSCRIPTION_ID and AZURE_TOKEN_CREDENTIALS
// WorkloadIdentityCredential, which narrows azidentity's default chain to
// the token file; on GCP GOOGLE_APPLICATION_CREDENTIALS, an external
// account file (gcp-credentials.json) that exchanges gcp.jwt, issued for
// the workload identity provider's https://iam.googleapis.com/ audience,
// and impersonates the service account. Clean removes from an environment
// every variable through which a cloud SDK would find a credential of its
// own, so a sign-in reaches only the process it was made for.
//
// # Input and output
//
// Token sends one bounded GET to the endpoint and returns the token's
// value; an error names the answer's status and never its body or the
// request token. WriteFile writes the file it is given. SignIn creates
// its directory 0700, writes each file there 0600 through WriteFile and
// returns KEY=value strings; the identifiers come from the lookup it is
// handed, never from the identity, which names only variables. Clean
// returns a copy of its input. Nothing else here does I/O.
//
// # Dependencies
//
// The standard library, and test/lab/capabilityprofile for the identities
// of the capability profile files.
package ciidentity
