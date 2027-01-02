// Package scim is SCIM v2 provisioning: an organization's identity
// provider's SCIM client provisions, updates, deactivates and deletes the
// provider's members and groups.
//
// Clients serves the SSO tag's SCIM client operations, which address the
// client of the organization's sign-in provider (SignInProvider: the
// default SAML provider when it is enabled, otherwise the default OIDC
// provider when it is, else ErrNoProvider) and admit only the principals
// orgadmin admits. Get answers the client without its secret, Create a
// new client with its secret, this once, refusing a second with
// ErrExists, Reset a new client ID and secret in the old one's place, and
// Delete deletes it; Reset and Delete end the old client's tokens. A
// secret is session.NewSecret's, kept as its SHA-256. Grant is the
// token endpoint's client-credentials grant: the secret compared in
// constant time earns a JWT of kind scim, aud Audience (the SCIM base
// URL), sub Subject and the client's ID, living TokenTTL, with a session
// of actor kind scim and channel UNKNOWN; every refusal is
// ErrInvalidClient, an organization whose tier lacks Feature among them.
//
// Provisioner serves /scim/v2 for the SCIM client a request's principal
// is (Scope, checking Feature at each request). A user is a member with
// an identity at the client's provider, whose subject is its userName, or
// its externalId when the provider's scimSubject is externalId, as an
// Entra ID provider's subject is its oid. CreateUser provisions a pending
// member, which its first sign-in makes active, or adopts the member
// holding the identity; ReplaceUser and PatchUser change its names,
// e-mail and active, where active false deactivates the member, ending its
// sessions in every account and disabling its personal keys, and true
// restores it; DeleteUser deactivates the member and deletes the user.
// Groups are kept with their members, which PatchGroup adds and removes.
// A PUT or PATCH that loses a race with another write of its resource
// reads it again and retries. Filter is the one filter served: eq on
// userName, externalId, displayName or id, and members[value eq ...];
// FilterOf refuses any other attribute with ErrInvalidFilter. Normalise
// reads Entra ID's capitalised operations and string booleans as the
// standard forms; Patch reads its path-less value maps. Every write
// carries its organization trail entry, whose actor is the client.
//
// ref: decision 0006 § "Human login"
// ref: decision 0021 § "The feature catalogue (PD-05)"
//
// # Input and output
//
// None of its own: Clients and Provisioner read and write through their
// stores, check features through featuresapi.Options and sign through
// Issuer. Secrets read crypto/rand, and kernel.NewULID the clock and
// crypto/rand.
//
// # Dependencies
//
// It imports the standard library, internal/kernel, internal/features/api,
// accessapi for the SCIM base URL and the token endpoint's path, and the
// access domain's orgadmin, port, session, sso and token packages.
// The access domain's HTTP adapter, SCIM adapter, postgres adapter and root
// use it.
package scim
