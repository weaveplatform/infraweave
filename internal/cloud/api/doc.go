// Package api is what other domains read of the cloud domain: Credentials,
// the port a run's phase reads its cloud credentials through, with
// PhaseRequest naming the phase by its Scope and Phase holding the
// Variable list it receives, or the Assumption list its private worker
// makes; AWSVariables, the names of the computed AWS credential
// variables; and the names of the computed Azure ones, ARMClientID to
// ARMOIDCTokenFilePath, with OIDCTokenPath, where a run's container reads
// its OIDC federation token.
//
// # Input and output
//
// None; it declares types, constants and an interface.
//
// # Dependencies
//
// It imports internal/kernel.
package api
