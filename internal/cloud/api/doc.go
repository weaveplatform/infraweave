// Package api is what other domains read of the cloud domain: Credentials,
// the port a run's phase reads its cloud credentials through, with
// PhaseRequest naming the phase by its Scope and Phase holding the
// Variable list it receives, the Assumption list its private worker
// makes, or the AzureExchange and the GCPExchange its worker makes with its
// own identity, naming the IdentityProvider of its pool; AWSVariables, the names of the
// computed AWS credential variables; and the names of the computed Azure
// ones, ARMClientID to ARMOIDCToken, with OIDCTokenPath, where a run's
// container reads its OIDC federation token; and GCPAccessToken, with
// GCPVariables, the computed Google Cloud access token variable; and
// Principals, the port infraweave uninstall lists and deletes the cloud
// principals an installation created through, each a Principal of the
// kind PrincipalEntraApplication or PrincipalGCPServiceAccount.
//
// # Input and output
//
// None; it declares types, constants and an interface.
//
// # Dependencies
//
// It imports internal/kernel.
package api
