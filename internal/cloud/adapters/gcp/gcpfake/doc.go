// Package gcpfake is Google's Security Token Service, IAM Credentials,
// IAM's service accounts and Cloud Storage's object reads for tests: Fake holds workload identity pool providers, each with the
// OIDC issuer and allowed audiences it trusts, an attribute mapping and an
// attribute condition in CEL, and service accounts with the IAM policy
// whose roles/iam.workloadIdentityUser bindings name the federated
// principals that impersonate them. It answers STS's token exchange of a
// run's OIDC federation token for a federated access token, and
// generateAccessToken for that token, as Google Cloud does, so Google's own
// external account credentials, a credential configuration file naming
// the fake as token_url and service_account_impersonation_url, are what
// call it. An exchange verifies the token as Google Cloud does: a provider the
// audience parameter names, an iss that is its issuer, a signature, alg,
// exp and nbf that verify against the issuer's discovery document and
// JWKS, an aud among the allowed audiences, a mapping of google.subject of
// at most 127 bytes, and a condition that holds over the mapped
// attributes. It records every call with the token's claims, whether they
// verified, the mapped subject and attributes and the answer, and FailNext
// makes it answer with a server error, quota exhaustion, a permission or
// not-found refusal, a body that is not JSON or no answer at all.
// DelayReads makes the first reads of each account created afterwards
// answer 404, as IAM does until it has replicated one.
//
// Options name an installation: the project its IAM creates service
// accounts in, the installation's own service account and a fixed token,
// as a Google Cloud host's metadata server issues its default account. A
// bearer is the installation's when it is that fixed token or an access
// token impersonation issued for that account; it alone creates, reads
// and deletes accounts, and generateAccessToken issues it a token for any
// account the fake's IAM created, recording the scopes, the lifetime and
// the token. AddObject registers a Cloud Storage object whose bucket only
// the IAM members it names read: a service account by the access tokens
// impersonation issued it, or a federated principal by its subject, an
// attribute or its pool, so a run proves which principal it holds by the
// content it read. GrantObject adds a member to an object's bucket
// after it is registered, standing in for an administrator's grant at
// run time.
//
// # Input and output
//
// It serves POST /v1/token with a form or JSON body, answering an
// exchange it refuses 400 with STS's OAuth error: invalid_grant for the
// token, its audience, its subject's size or the condition, and
// invalid_target for an audience that names no provider; no answer holds
// the token. It serves POST
// /v1/projects/-/serviceAccounts/{email}:generateAccessToken with a
// federated access token as its bearer, answering 401 UNAUTHENTICATED for
// another token, 404 NOT_FOUND for an unknown account and 403
// PERMISSION_DENIED where no binding names the principal. It serves POST
// /v1/projects/{project}/serviceAccounts, answering 409 ALREADY_EXISTS
// for an account ID the project holds, and GET of it, listing the
// project's accounts ListPage at a time with a nextPageToken, and GET and DELETE
// /v1/projects/{project}/serviceAccounts/{email}, answering 404 NOT_FOUND
// for an account it does not hold; each answers 401 UNAUTHENTICATED for a
// bearer that is not the installation's and 403 PERMISSION_DENIED for
// another project. It serves GET /storage/v1/b/{bucket}/o/{object},
// answering an object's content with alt=media and its metadata
// without, 401 UNAUTHENTICATED for a bearer it did not issue, 404
// NOT_FOUND for an object it does not hold and 403 PERMISSION_DENIED for
// a bearer no member names. It serves GET and POST /tokeninfo with
// access_token, answering the e-mail of the service account a token it
// issued is for when the token carries EmailScope, no e-mail for one
// without it, and 400 invalid_token for any other. Created lists the accounts it holds, AddCreated adds one as an
// earlier create would have, and AddProject adds a project the
// installation administers. Issuers are
// discovered through SetIssuerClient's client, and SetClock moves the
// time tokens expire against.
//
// # Dependencies
//
// It imports chi, cel-go for the mapping and the condition, and the cloud
// domain's federationtest for the token's verification. The acceptance
// suite constructs it.
package gcpfake
