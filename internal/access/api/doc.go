// Package api is what other packages call of the access domain:
// Authenticator, the middleware internal/app puts in front of every API
// route, which puts the principal in each authenticated request's
// context, given each route's Access: Account, Organization, Public or
// Worker; WithBearer and BearerFrom carry a worker session token's Bearer
// on the worker API's requests, and WithClientAddr and ClientAddr the
// client's address on every request it admits, which a domain's handler
// records in an audit entry. Recheck repeats the authentication and the
// decision of a request while its answer goes on, through what the two
// middlewares left on its context.
// LoginPattern is the break-glass login's route, beside the APIs, the
// sign-in patterns are the routes of a sign-in through an organization's
// OIDC provider, the OAuth patterns are the authorization server's for MCP
// clients, and the federation patterns the federation issuer's discovery
// document and JWKS.
// Authorizer decides the authorization checks for every domain: whether a
// principal may perform an action in a space, the spaces in which it may,
// whether it holds an action in any, and the actions it holds in one.
// StateReader decides a read of a stack's state through the state backend
// by any caller but a run on its own stack: the first of SPACE_READ,
// STACK_STATE_READ and STACK_STATE_DOWNLOAD it lacks on the stack's
// space, a run holding them as its stack does.
// ChatAuthorizer decides what a request from Slack or Microsoft Teams, which
// the caller has verified, may do in the account that received it: a
// ChatAccess that answers each action in each space, allowing nothing unless a
// channel grant, a managed user or a login policy does.
// Requirer is the middleware internal/app puts after authentication,
// deciding each operation's Required: its action on its Subject, which
// ParseSubject reads from x-infraweave-subject, naming the space through
// a path parameter, a body field or a query parameter, or none; a domain
// resolves its
// entities' spaces for it with a SpaceOf, ErrNoSubject for an entity the
// account lacks. Spaces is what a domain that stores a space's ID calls to
// find a space by its slug, read the slugs of an account's spaces and
// hold a space in its transaction, ErrNoSpace for one the account lacks,
// and SpaceGuard is what such a domain registers, so the space tree
// refuses a delete or a move that would strand its rows. A registered guard may
// also implement SpaceChangeGuard for prospective parent/inheritance checks and
// transactional job enqueueing under the subtree locks. Bindings is
// what a domain that keeps actors, such as stacks, calls to bind them to
// roles in spaces, read, move and delete their bindings, ErrNoBinding for
// a binding the account lacks and ErrBindingHeld for one it holds, and
// Grants explains which of its stacks a space's grants reach. Action is the
// action catalogue roles are built from: the reference's Action enum, which
// specref generates into actions.gen.go from the introspection snapshot
// and actions.yaml's rows (subject, fallback, disabled, deprecated), then
// infraweave's own account actions on API keys, sessions, managed users
// and groups (Infraweave, and Anywhere for the reads any space's admin
// holds), and the pseudo-actions ACCOUNT_ADMIN, ORGANIZATION_ADMIN and
// AUTHENTICATED; Actions and ActionOf read it. Deleted is the event an
// account's deletion appends, one per account of a deleted organization,
// with DeletedSchema its document's schema; the domains that keep an
// account's rows consume it and delete them. Tokens mints and verifies
// the worker protocol's tokens: a worker session token
// (WorkerAudience), a run token (RunnerAudience), an in-run API token
// for an InRunRequest, and an OIDC federation token for a
// FederationRequest, whose caller is a FederationStack or a
// FederationModule, ErrInvalidToken for any other token presented as one
// of the first two. FederationTrusts renders the issuer, audience and
// subject a relying party trusts a caller's runs by before they exist,
// ErrRunSubject for a subject template that names each run.
// PlatformAssertions signs the server's own client assertion for an
// audience under the same issuer, with a subject no run's token holds.
// Runs is the back edge, which the runs domain
// implements, that an in-run API token's authentication reads its run's
// RunAccess through.
//
// ref: decision 0007
// ref: decision 0006 § "Token kinds"
//
// # Input and output
//
// None; it declares interfaces and types.
//
// # Dependencies
//
// It imports internal/kernel and the standard library. internal/app
// imports it; the access domain's HTTP adapter implements it, its authz
// package implements Authorizer, its oauth
// package serves the OAuth patterns, its space package implements Spaces
// and consults each SpaceGuard, and its role package builds the system roles from the
// catalogue.
package api
