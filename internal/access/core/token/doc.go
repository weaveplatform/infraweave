// Package token issues and verifies the API-facing JWTs, signs the OIDC
// federation tokens, and rotates the keys of both purposes, APIToken and
// Federation, apart.
//
// Service.Issue signs a Request with the api-token purpose's active key
// (ES256, through go-jose and a platform/crypt/signer Signer), creating the
// first key when there is none. The claims are exactly iss, aud as one
// string, sub, jti (the session ULID), iat, nbf equal to iat, exp and
// iw_kind (Kind: api_key, or operator for the operator API's token, worker
// and runner for the worker protocol's, run for an in-run API token, scim
// for an organization's SCIM client's), and
// for an OAuth access token scope, its scopes separated by spaces. An
// in-run API token's iss is WithRunIssuer's.
// Service.Verify accepts ES256 alone, so alg none and
// every HMAC algorithm fail, checks the signature against the key the kid
// names, and requires its kind's issuer, exactly the one audience, the claims
// above and iat, nbf and exp within Leeway of now; every refusal wraps
// ErrToken. Public keys are cached per replica, and an unknown kid reloads
// them at most once a second; a replica rereads which key is active every
// SignerRefresh.
//
// FederationService holds the Federation purpose's keys, which sign
// Policy.Algorithm (auth.federation.algorithm: RS256 on RSA 3072 by
// default, PS256 or ES256). Sign signs a caller's claims as a JWT with the
// active key, FederationKeys answers the published keys, next, active and retiring,
// as JWKs with kid, use sig and alg, from a per-replica cache reread
// every SignerRefresh, and FederationKey finds one by kid, an unknown kid
// reloading the cache at most once a second. Sign and FederationKeys create
// the first federation key on first use; Rotate never does, so an
// installation that never federates generates no RSA key.
//
// Keys pass through StateNext, StateActive, StateRetiring and
// StateRetired. Policy.Plan is the rotation due at a time: a next key
// KeyLifetime minus NextLead into the active key's life, a promotion once
// the active key is KeyLifetime old and the next key has verified for
// MinPublished, and retirement RetireGrace after the last token a retiring
// key can have signed expires. Manual rotation creates the first key and
// replaces none. Service.Rotate and FederationService.Rotate are the two
// halves of authn.keys.rotate, each in its own Store.Rotate transaction;
// each new key's Step carries its purpose's Algorithm.
//
// ref: decision 0006
//
// # Input and output
//
// None of its own: keys come from a Store, which applies a rotation's
// steps in one transaction, and the clock is the caller's. It logs nothing.
//
// # Dependencies
//
// It imports github.com/go-jose/go-jose/v4 and its jwt package,
// internal/kernel and platform/crypt/signer. The access domain's postgres
// adapter implements Store, and its root constructs the Service.
package token
