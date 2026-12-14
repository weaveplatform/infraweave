// Package auth holds the acceptance steps of features/auth: the token
// exchange and API sessions, API keys and personal keys, browser sign-in
// and its sessions, break-glass sign-in, the organization's identity
// providers and the sign-in through its OIDC, SAML and GitHub OAuth
// providers, provisioning through SCIM with a SCIM client's tokens, the
// OAuth server, signing tokens with a KMS key, the
// federation issuer's discovery document and JWKS, read with no
// credential and through go-oidc, and the generic relying parties of a
// run's federation token: Vault's jwt auth method and a Kubernetes API
// server's JWT authenticator, each discovering the scenario's issuer
// through an HTTPS front.
//
// # Input and output
//
// It sends requests to the scenario's servers through pkg/sdk and the
// browser's cookie jar, and a SCIM client's credentials to their token
// endpoint, seeds and reads their database through SQL,
// plays GitHub's authorization page against githubfake, creates Vault
// Transit keys for KMS signing, and opens a signing key's
// sealed private half under the scenario's keyring to sign a token a
// relying party verifies. It configures a jwt auth method, its roles from
// test/fixtures/federation/vault, a policy and a KV secret through Vault's
// API, starts a Kubernetes control plane of the scenario's own and writes
// its ConfigMaps and RBAC objects, and presents tokens to both. It runs
// scim2-cli in a container of the image test/deps pins against /scim/v2,
// writes its report to scim-protocol-compliance/ under the suite's output,
// and judges it by the departures scim_departures.json records, which the
// package embeds.
//
// # Dependencies
//
// It builds on harness.World, harness.Jar, harness.IssuerFront,
// harness.GitHubProxy and harness.Launchers, which run scim2-cli, test/deps for
// Vault, the Kubernetes control plane, the scim2-cli image and the waits on
// another replica, githubfake for GitHub, kernel for the
// IDs it seeds, platform/crypt for a sealed column, go-jose to sign,
// go-oidc as a relying party, client-go as the Kubernetes administrator,
// and crewjam/saml for the NameID formats of the in-process SAML identity
// provider.
package auth
