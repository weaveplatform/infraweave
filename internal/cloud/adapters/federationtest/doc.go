// Package federationtest is what the cloud token service fakes share to
// verify an OIDC federation token as a cloud does before it exchanges
// one. Verifier discovers an issuer with go-oidc, through the HTTP client
// it is given, and verifies a token's signature against the issuer's
// JWKS, its alg against the algorithms the discovery document names, its
// iss, exp and nbf, answering the token's claims; each fake then applies
// its cloud's audience and claim matching to them. Issuer is an OpenID
// Provider for the fakes' unit tests: a discovery document and a JWKS
// over chi, and the tokens it signs.
//
// # Input and output
//
// Verify reads the issuer's discovery document and JWKS once per issuer,
// over the Verifier's client, and keeps the provider. It answers the
// token's claims, or an error that ErrMalformed, ErrUnknown, ErrUnverified
// or ErrExpired classifies, which never holds the token. Issuer serves GET
// /.well-known/openid-configuration and GET /jwks, and Sign answers a
// compact JWS of the claims it is given, signed ES256 with the issuer's
// key or with another key a test names.
//
// # Dependencies
//
// It imports go-oidc, go-jose and chi. The fakes of AWS STS, Google's
// Security Token Service and IAM Credentials, and Entra ID construct it.
package federationtest
