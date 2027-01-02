// Package mfa is the access domain's security keys: a member registers
// FIDO2 security keys through WebAuthn and asserts with them, and an
// organization admin enforces MFA, after which a sign-in through any
// identity provider completes only after an assertion.
//
// The RelyingParty speaks WebAuthn through go-webauthn for the public URL,
// whose host is the relying party ID and whose origin is the one origin a
// ceremony may come from. A public URL whose host is an IP address has
// none, since WebAuthn names a relying party only by a domain name: the
// server still starts, and the Service refuses every ceremony and the
// enabling of enforcement with ErrNoRelyingParty. The RelyingParty asks
// for no attestation and accepts EdDSA, ES256 and RS256 credentials
// alone, each allowed by the FIPS 140-3 module; CheckAttestation refuses an attestation of a format other than
// none, packed or fido-u2f, or of another algorithm, before the library
// verifies it. An assertion whose signature counter does not increase is
// a clone's, and refused.
//
// The Service begins a ceremony for a Holder, a member's browser session
// or a sign-in held for its member's assertion, and stores its challenge,
// used once within five minutes and only by the same holder. A held
// sign-in registers only a member's first key. Own lists a member's own
// keys whatever its role. Keys lists every key of the
// organization to its organization admins and a member's own to any other
// member; Delete deletes a member's own key, or any key for an
// organization admin, and DeleteAll the caller's own, refusing a member's
// own last key while MFA is enforced. Toggle flips enforcement for an
// organization admin, a member needing a re-authentication within ten
// minutes, and enabling it needs an enabled OIDC or SAML provider and ends
// every other person's session of the organization.
//
// # Input and output
//
// Input is a ceremony's holder and the browser's credential or assertion
// as JSON, and the principal of a key or enforcement operation. Output is
// a ceremony's options as JSON, a registered or used Key, the keys listed
// or deleted, the organization's enforcement, and the sessions enabling it
// revoked, dropped through Deps.Drop.
//
// # Dependencies
//
// go-webauthn verifies the ceremonies; the Store, the access domain's
// PostgreSQL adapter, keeps the keys, challenges and enforcement; Sessions
// reads a member's session for its re-authentication; and Admins,
// orgadmin's service, decides the organization role.
//
// ref: decision 0006 § "Human login"; report 36 § 6
package mfa
