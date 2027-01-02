// Package terraformlogin serves Terraform's login protocol, login.v1,
// which terraform login and tofu login speak unchanged: the authorization
// code grant with PKCE S256, from a public client whose ID is ClientID,
// to a loopback listener of the CLI's.
//
// Check is the authorization endpoint's rule for a request: the client,
// the response type code, an S256 challenge and a loopback http redirect
// URI; a refusal is an *oauth.Error answered in place. Authorize issues a
// code for the account a member's browser session authorized the login for,
// which must admit them, and answers the redirect URI with the code and the
// request's state. A code lives Deps.CodeTTL. Redeem exchanges a code,
// once, before its end, with the verifier of its challenge and for its
// redirect URI, for a token of iw_kind user standing for a new session
// of channel TERRAFORM_CLI of the code's member in the code's account,
// living Deps.TokenTTL; the session has no parent, so it outlives the
// browser session's logout, and it replaces the member's earlier session
// of the channel in the account. A spent code presented again ends the
// session it issued; every refused code is invalid_grant. Expire deletes
// codes a day after their end.
//
// ref: decision 0014 § "Routes and packages"
// ref: decision 0006 § "Terraform login"
// ref: decision 0006 § "Token kinds"
// ref: decision 0006 § "Sessions"
//
// # Input and output
//
// None of its own: Service reads and writes codes and sessions through
// Store, signs through Issuer, and reads crypto/rand for codes.
//
// # Dependencies
//
// It imports the standard library, internal/kernel and the access
// domain's oauth, port, session and token packages. The access domain's
// HTTP adapter, postgres adapter and root use it.
package terraformlogin
