// Package accesshttp is the access domain's HTTP adapter. Server is its partial
// of the API's strict server, which internal/app embeds under the
// AccessAPI alias: POST /auth/token (apiKeyUser) exchanges a secret API
// key for an API token; viewer answers the caller; sessions,
// sessionDelete, sessionDeleteAll and logout list and revoke the caller's
// account's sessions, logout clearing a browser session's cookie;
// cliConfirmationToken seals a CLI token from a member's browser session
// to the CLI's key, answering 403 to any other credential and 422 naming
// pubKey to a key it cannot seal to; authAccounts and authSessionAccount
// list the accounts that admit the caller's member and switch to one,
// any other answering 404, and an entry, a CLI token or an OAuth consent
// whose admission through the account's managed user groups finds no seat
// answering 403 limit-reached; apiKeys, apiKeyCreate, apiKey, apiKeyUpdate,
// apiKeyReset, apiKeyDelete and apiKeyEnableNonAdminManagers manage the
// account's API keys, where a key of another account answers 404, input
// the service refuses 422 validation-failed, and an API key or run 403
// forbidden while the account does not let API keys manage API keys; the
// Account Settings operations read and set the settings no other domain
// owns, where only a member flips accountToggleAPIKeyManagementFromNonHumans,
// any other caller answering 403, a refused security email or redirect
// host answers 422 validation-failed, confirming the deletion of an
// unmarked account or its organization's last answers 409 invalid-state,
// and an account gone since its token was issued answers 404; id, name
// and type read the caller's account, name through Accounts. The Organization tag's operations, through
// orgadmin.Service, read the caller's organization and update its name,
// session lifetime and idle timeout, each limit a positive number of
// seconds no longer than the installation's, or null to clear it, create,
// claim, rename and delete its accounts by slug, set and clear an
// account's limits, list, deactivate and grant or revoke organization-admin
// to its members, manage its organization keys, whose secret only their
// creation answers, and read its limits and each account's usage: a
// member without organization-admin answers 403 forbidden, an account,
// member or key of another organization 404, a slug in use or a claim of
// a claimed account or a deletion of the last 409, and input the service
// or features domain refuses 422 validation-failed. The tag's identity
// provider operations, through sso.Service, list, create, change and
// delete the organization's providers and choose the default per kind,
// never answering a secret: a provider of another organization answers
// 404, a kind whose feature the organization lacks 403
// feature-not-in-tier or feature-disabled, and invalid or immutable
// settings 422 validation-failed naming the field. The SSO tag's OIDC
// operations and hasSSO, through the same service, read, create, replace
// the claim mapping of and delete the organization's default OIDC
// provider, answering its settings without the secret and its admin
// login null until a sign-in enables it, and answer whether the
// organization has an enabled OIDC or SAML provider: a member without
// organization-admin answers 403 forbidden, no default OIDC provider 404,
// a second 409 already-exists, and invalid settings or a host whose
// discovery document is unusable 422 validation-failed naming the body's
// field. The SSO tag's SAML operations do the same for the default SAML
// provider, answering the metadata it was given, XML or URL, never its
// signing key; metadata that is not one identity provider's 422
// validation-failed naming metadata, and a metadata URL that cannot be
// fetched 502 upstream-error. The SSO tag's oidcSubjectTemplate, through the settings service,
// answers the subject template in effect for the caller's account to its
// account admins and the organization admins in it: anyone else answers
// 403 forbidden naming ACCOUNT_ADMIN. The Managed Users
// operations, through the user and group services, invite, read, update,
// remove and resend the invitation of the account's managed users, record
// invite and role change requests, and manage its groups: a managed user
// or group of another account answers 404, a second invitation of one
// member or address 409 invalid-state, a group name in use 409
// already-exists, a role change request from anything but a member 403,
// a seat beyond the pool 403 limit-reached and input the service refuses
// 422 validation-failed. A managed user's loginMethod is the kind of the
// identity provider its member last signed in through, GitHub OAuth as
// GITHUB and EMPTY before any. An invitation's and a new group's roleBindings,
// an API key's accessRules and roleBindings, and a managed user's
// accessRules, which replace those it holds, are stored as role bindings
// in the transaction that writes the actor, through Atomic, all or none:
// an access rule binds the system role its level names, NONE none, and
// an element whose role or space the account lacks or whose space the
// caller does not administer is refused at its pointer, 422
// validation-failed, as is dropping an access rule in such a space.
// Each view's accessRules are the bindings its access rules made, and an
// ApiKey's admin and spaceCount read its bindings. The Personal API Keys operations create a personal
// key owned by the calling member, answering 403 forbidden to any other
// caller or while the account turns personal keys off, and list, count
// and disable the account's personal keys, a key of the account's own
// answering 404 to the disable; every ApiKey answer names a personal
// key's owner. Every User answer, of apiKeyUser, viewer and
// authSessionAccount, is composed from the principal, the user service's
// Profile (identityProvider, EMPTY before a sign-in through a provider and
// for an API key, email, avatarURL, since and isFirstUser), the mfa
// service's Own keys, and the apikey service's Held: apiKeys,
// ownedApiKeys and canCreatePersonalApiKey are
// that service's answers from its own rules, never a copy of them, and
// actions the evaluator's actions on each space of the
// account where the caller holds any. Each ApiKey's
// allowedActions is the apikey service's Actions, and a change its
// managers' rule refuses answers 403 forbidden naming the action; each
// Session's and ManagedUser's is the evaluator's account actions on its
// kind. The Spaces operations, through space.Service, list the spaces
// of the account the caller may read, by slug and filtered by the actions
// input names, and read, create, change, move and delete one by slug;
// allowNonAdminSpaceCreation and accountToggleAllowNonAdminSpaceCreation
// read and flip the setting that service owns. A Space's accessLevel and
// allowedActions are the evaluator's actions on it, and its parentSpace
// the parent's slug, null for the top space. A parent the account lacks
// answers 404, a change the service's rule withholds 403 forbidden naming
// SPACE_ADMIN, and a missing name, labels breaking the label rule or a
// change the tree refuses 422 validation-failed naming each reason or
// label. The Roles operations, through role.Service, list the account's
// system and custom roles by slug and read, create, replace, patch and
// delete a custom one, each Role with its actions in catalogue order and
// its bindings to users, groups and API keys: a role the account lacks
// answers 404, a slug in use 409 already-exists, a role with bindings
// 409 invalid-state, and a system role's change or a disabled action 422
// validation-failed, the action named at its pointer. The role binding
// operations, through binding.Service, read, create one or a batch of,
// replace, patch and delete the bindings of managed users, groups and
// API keys, and list an actor's: each needs SPACE_ADMIN on the space it
// binds in, an element refused at /bindings/<index>/<field> of a batch
// that writes none, a binding the account holds 409 already-exists, a
// change of its actor 422 validation-failed, and a binding or actor the
// account lacks 404. The grant views, through holder.Service, list the
// managed users, groups and API keys whose bindings reach a space, and
// the users and keys whose live sessions do, with their suggestions:
// each grant names its role and the space it is bound on by slug, its
// source and binding, a user's through the group that gives it, and a
// session view each role once by its origin; the route table answers 404
// for a space the caller cannot read and 403 for one it does not
// administer. The update routes of spaces, API keys, managed
// users, managed user groups, roles and role bindings serve the API's update semantics through httpkit/strict: the
// item GET, the PUT and the PATCH answer the version they answer as a
// strong ETag; PUT and DELETE pass their If-Match to the service, which
// checks it against the row it locks; a PATCH merges its RFC 7396 patch
// into the entity's input view, the read model projected onto the PUT's
// input, and writes the result through the PUT's path expecting the
// version it read; and a stale If-Match answers 412
// precondition-failed, changing nothing. An absent member of a PATCH
// keeps its value; a null one is absent from the merged input, so the PUT
// resets it, or, for apiKeyUpdate, whose absent members keep, keeps it.
// The OAuth consent operations, which the console's consent
// page calls, read an authorization request, approve it for an account
// that admits the caller's member, and deny it, approve and deny
// answering where to send the browser: only a member's browser session
// may call them, any other caller answering 403 forbidden, as does an
// account that does not admit the member or a redirect host that is
// neither loopback nor on the account's allowlist, and a request decided,
// expired or unknown answers 404. OAuth serves the authorization server's
// metadata, registration, authorization and token endpoints at
// accessapi's OAuth patterns, which answer OAuth's JSON errors, 401 for
// invalid_client and 400 otherwise, and never cache a token answer. TerraformLogin
// serves Terraform's login protocol at accessapi's TerraformLoginPattern and
// TerraformTokenPattern: the authorization endpoint sends a browser with no
// session to sign in, returning to it after, and shows a member's a page
// that asks whether Terraform may sign in as them, and to which of the
// accounts that admit them; the form it posts back, with an Origin of the
// public URL, sends the browser to the CLI's listener with a code, or
// cancels the login with a page that says so. A refused answer is a 403
// page. Both endpoints answer OAuth's JSON errors with
// 400 and never cache an answer. The
// token endpoint's client credentials grant reads a SCIM client's ID and
// secret from HTTP Basic, form-encoded, or from the form, and refuses
// both at once with invalid_request; an invalid_client after Basic
// carries a Basic challenge. scimSettings, createOauthClientForSCIM,
// resetOauthClientForSCIM and deleteOauthClientForSCIM, through
// scim.Clients, manage the SCIM client of the organization's sign-in
// provider: no enabled OIDC or SAML provider answers 422
// validation-failed, a provider with a client 409 already-exists and one
// without 404; the secret is answered by a create or reset alone. A
// sign-in through a provider whose SCIM client has not provisioned the
// identity is refused with 403 not-provisioned. The identity provider
// settings answer and take scimSubject for OIDC and SAML, and managed
// users and groups answer their SCIM projections.
// SignIn serves the sign-in through an organization's identity providers
// at accessapi's sign-in and OIDC patterns, through sso.SignIn: the
// organization's choice, sent on when the installation has one; its
// enabled providers, sent on when it has one; a start, which sets the
// __Host-infraweave_sso cookie and answers 302 to the provider; and the
// callback, which sets the session's cookie and answers 302 to return_to;
// a GitHub OAuth provider's callback is accessapi's GitHub callback
// pattern, which refuses a user without an active membership of the
// GitHub organization with 403 forbidden. Every refusal answers a page naming its code, never a problem: 400 for
// a request this browser did not start or that expired, 401 for a token
// that fails a check, 403 for a deactivated member, another member, a
// browser that may not start the purpose, a full seats limit
// (limit-reached) or a kind outside the tier (feature-not-in-tier), 404
// for no such organization, provider or purpose, 502 for a provider that
// failed and 503 for an unreachable database. The back-channel logout
// answers 200, or 400 invalid_request for a logout token it refuses. At
// accessapi's SAML patterns it serves the organization's service provider
// metadata as application/samlmetadata+xml, and the assertion consumer
// service, which finishes a SAML sign-in as the callback does an OIDC one
// and answers a Response that names no request 303 to the start of a
// sign-in through the provider its issuer names. A SAML start's cookie is
// SameSite=None, as the identity provider posts the Response cross-site.
// logout's Session also answers logoutUrl, through sso.SignIn.LogoutURL.
// oauthRedirect, oauthToken and oauthUser sign in through the
// organization's GitHub OAuth provider, the organization the
// installation's sole one or the organization query parameter's:
// oauthRedirect answers the authorization URL and a temporary token, also
// set as the __Host-infraweave_sso cookie, or enabled false with no
// enabled provider; oauthToken redeems the code with the state and the
// temporary token and answers the session's ID; oauthUser signs in with a
// GitHub token and answers the User. The latter two set the session's
// cookie. A bad, used or expired state, a wrong temporary token or a
// token GitHub refuses answers 401 unauthenticated, a user outside the
// GitHub organization or a deactivated member 403 forbidden, a kind
// outside the tier 403 feature-not-in-tier, no such organization or
// provider 404, and GitHub failing 502 upstream-error.
// FederationDiscovery serves the federation issuer's discovery document
// and JWKS, through the core federation package, for GET and HEAD at
// FederationDiscoveryPatterns: accessapi's federation patterns and, for
// an issuer with a path, both under it too. Both answer JSON with
// Cache-Control: public, max-age=3600, the JWKS the published federation
// keys alone, and a failed read of the keys the problem it is, which no
// cache keeps.
// organizationMemberLinkCreate, through linking.Service, opens a link that
// merges the body's member into the path's for an organization admin and
// answers its page's URL: a member of another organization answers 404,
// the same member twice, a deactivated member or one without an identity
// 422 validation-failed, and an open link of the pair 409 already-exists.
// identityFederationUnlink removes the caller's member's identities of a
// kind but the one its session signed in through and answers those left:
// a principal that names no member answers 403, a kind the member holds
// none of 404, and the session's own identity alone or the member's last
// 422 validation-failed. The viewer's identity lists its member's
// identities. Linking serves a link's page and its sign-in starts at
// accessapi's link patterns, which answer pages as the sign-in's do, 410
// link-ended for a link that expired or completed and 403 not-linked or
// other-browser for a sign-in the link refuses.
// The security key operations, through mfa.Service, list the keys the
// caller may see, every key of the organization to an organization admin
// and a member's own to any other member, and delete one or all of the
// caller's: another member's key answers 404 to a member without
// organization-admin, a principal of no member 403 to deleteAll, and a
// member's last key while the organization enforces MFA 422
// validation-failed. enforceMFA and accountToggleEnforcingMFA read and
// flip the organization's enforcement for its organization admins: a
// member's session not re-authenticated through a provider within 10
// minutes answers 403 forbidden, and enabling it without an enabled OIDC
// or SAML provider 422 validation-failed. MFA serves the security key
// ceremonies at accessapi's MFA patterns for the browser holding a sign-in
// that awaits its key, by its __Host-infraweave_sso cookie, or else a
// session: the page, whose nonce-bound script registers a first key and
// asserts, and each ceremony's begin and finish, which need an Origin of
// the public URL (else 403) and a JSON body or none (else 415) and answer
// problems: 401 with neither holder, 403 for a principal of no member or
// a cloned key, 404 for an unknown or used challenge, 409 for a
// registration where a held sign-in's member has a key or an assertion
// where it has none, and 422 for a registration the relying party
// refuses or for any ceremony on a server whose public URL's host is an
// IP address, which has no relying party. The assertion that completes a held sign-in sets the session's
// cookie, clears the request's, and answers where to send the browser.
// A callback whose sign-in is held keeps the request's cookie and answers
// 302 to the security key page, and a sign-in that cannot be held, such
// as oauthUser's under enforcement, answers 403 mfa-required.
// OperatorServer is its partial of the operator API's
// strict server, which internal/app embeds under the AccessOperatorAPI
// alias: organizations, organizationCreate, organization,
// organizationDelete, organizationBreakGlassSet and
// organizationBreakGlassDelete, naming an organization by slug, where a
// slug in use answers 409 already-exists, an organization that does not
// exist 404 and input the service refuses 422 validation-failed naming
// each field; no answer carries a password hash. Authenticator is
// accessapi.Authenticator: the middleware that turns a bearer token, or
// a browser session's cookie, into the request's principal, or answers
// 401 unauthenticated with WWW-Authenticate: Bearer; a cookie
// authenticates a write only with an Origin of the public URL.
// NewAuthenticator's admits API tokens and cookies, each route's access
// mapping to an authn.Reach, NewOperatorAuthenticator's operator tokens
// alone, and NewWorkerAuthenticator's worker session tokens on
// accessapi.Worker routes and run tokens on accessapi.Runner routes, and
// those routes alone, putting the token's accessapi.Bearer on the
// request's context. NewStateAuthenticator's admits HTTP Basic
// credentials on accessapi.State routes alone: a run token under the user
// name run, and under api an API key's <id>:<secret>, through the tokens
// authn.Exchanges keeps, or a token the API admits on an account's route;
// anything else is challenged with Basic realm="infraweave-state".
// NewRegistryAuthenticator's admits accessapi.Registry routes alone, with
// a bearer that is a token the API admits on an account's route or an API
// key in the registry's token form, and challenges nothing:
// a request it cannot authenticate passes with no principal. Login serves the
// break-glass login's form and sign-in at accessapi.LoginPattern, which
// sets the session's __Host- cookie and answers 303 to the console.
// Require is accessapi.Requirer: it decides an operation's action on the
// account's top space, in any space, or on the space of the entity a path
// parameter, body field or query parameter names, found through the
// lookups Subjects holds;
// an entity the account lacks and one whose space the caller cannot read
// answer one 404 not-found, an action the caller may not perform 403
// forbidden naming it, and an entity kind no lookup is registered for 501.
// A run's token is refused a visible run, task or log that RunDenied
// keeps from it, which only the entity's kind tells apart.
// It reads at most a mebibyte of a body for its field and leaves the body
// whole for the handler.
//
// ref: decision 0007 § "Evaluation"
// ref: decision 0022
//
// # Input and output
//
// HTTP requests and responses in the generated servers' types. Every
// refused credential answers one problem whose detail names no part.
// Nothing is logged.
//
// # Dependencies
//
// It imports the access domain's apikey, authn, breakglass, federation,
// linking, loopback, group, member, mfa, oauth, operator, orgadmin, organization, port, session,
// settings, space, sso and user packages, accessapi,
// featuresapi for limit-reached and a feature's refusal, internal/kernel, chi, go-jose for the federation keys, the generated servers of both APIs, and
// platform/httpkit's apisearch, page, problem, ratelimit and strict. Only the access domain's root
// imports it.
package accesshttp
