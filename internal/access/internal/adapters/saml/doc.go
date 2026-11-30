// Package saml is the access domain's SAML adapter: Party is
// sso.SAMLParty, every organization's SAML 2.0 service provider, built per
// call over crewjam/saml's x/samlsp from the provider's settings and its
// sealed RSA-2048 signing key, whose self-signed certificate it derives
// the same on every call. The service provider's entity ID is its metadata
// URL; its metadata names one assertion consumer service, with HTTP-POST,
// its signing certificate and no encryption key, so no identity provider
// encrypts an assertion to it. It signs each AuthnRequest with RSA-SHA256
// in the HTTP-Redirect binding and asks for the provider's NameID format.
// A Response must answer the request the sign-in stored, from the
// provider's identity provider, within 60 seconds of clock skew, with no
// SHA-1 signature or digest, and an assertion the organization has not
// accepted before: Replay records each accepted assertion's hash, the
// SHA-256 of its issuer and ID, until it expires. Unsolicited Responses
// are never accepted. Metadata must name one identity provider, and one
// whose algorithms are SHA-1 alone is refused. Metadata from a URL is
// fetched over HTTPS through the installation's outbound client, capped
// at 1 MiB, and refreshed hourly; a failed refresh keeps the last good
// metadata.
//
// ref: decision 0006 § "Human login"
//
// # Input and output
//
// HTTPS GETs of each SAML provider's metadata URL through Options.Client,
// and the Replay store's writes. It logs nothing itself: Options.OnFetchError
// hears of each failed metadata fetch. Errors name the check that failed,
// marked sso.ErrToken for a refused Response, sso.ErrMetadata for refused
// metadata and sso.ErrProvider for metadata that cannot be fetched.
//
// # Dependencies
//
// It imports github.com/crewjam/saml and its x/samlsp, goxmldsig and the
// access domain's sso package and the kernel. Only the access domain's
// assembly imports it.
package saml
