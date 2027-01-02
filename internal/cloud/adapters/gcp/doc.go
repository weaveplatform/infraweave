// Package gcp is the cloud domain's Google Cloud adapter: Settings are
// cloud.gcp, the installation's project and the identity the server acts
// in it as, and Client is that identity as integration.ServiceAccounts, which
// creates and deletes each stack's Google Cloud integration's service
// account in the project and mints the account's access tokens. The
// installation's own token comes from its host: with identity default the
// metadata server's token of the Google Cloud host's default service
// account; with aws or azure the host's identity token, from
// hostidentity.AWS or hostidentity.Azure, exchanged through
// golang.org/x/oauth2's external account token source at Google's
// Security Token Service for a federated token, which impersonates
// cloud.gcp.service_account. No key file is ever read. Validate refuses
// settings the server cannot start with, naming the setting, and Ready
// asks the identity for its first token, which the server checks before
// it serves.
//
// # Input and output
//
// It calls POST {iam}/v1/projects/{project}/serviceAccounts, answering an
// account that exists already by its email alone; GET on an account's
// email, which IAM may refuse with 404 until it has replicated a new
// account; DELETE
// {iam}/v1/projects/{project}/serviceAccounts/{email}, taking 404 as
// deleted; and POST
// {iamcredentials}/v1/projects/-/serviceAccounts/{email}:generateAccessToken
// with the scopes and the lifetime. Google Cloud refusing or failing a call, or
// the installation's own token, is a *integration.GCPRefused with the HTTP status
// and Google's error.status or OAuth error; no error holds a token.
//
// # Dependencies
//
// It imports the domain's core and hostidentity packages,
// cloud.google.com/go/compute/metadata and golang.org/x/oauth2. The
// domain's root constructs it from cloud.gcp; its tests run against
// internal/cloud/adapters/gcp/gcpfake, identityfake and awsfake.
package gcp
