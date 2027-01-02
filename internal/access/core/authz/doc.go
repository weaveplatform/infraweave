// Package authz is the authorization evaluator. Build makes an account's
// Snapshot from its authorization rows at one authz_version: the space
// tree with each space's parent and inherit_entities, the roles with
// their actions (a system role's from role.SystemActions), the bindings
// by actor and the managed user groups by name. A snapshot never changes
// once built. Its Authorize decides whether a principal, as a Who, may
// perform an action in a space: an account admin, who holds space-admin
// on the top space, may do every action; otherwise the actor set (a user
// and the groups its teams name, an API key and its teams, a personal
// key's owner, or a run's stack with an implicit space-reader on its home)
// is matched against resident grants on the space, propagated grants on
// its ancestors and inherited grants on descendants whose path up to it
// inherits, each inherited grant contributing space-reader's actions
// only. RunDenied refuses a run principal the state, run, task and log
// actions whatever it holds, Authorize applying it without a subject and
// the API's Requirer with the entity it reads; its one exception is
// StateRead, the first of SPACE_READ, STACK_STATE_READ and
// STACK_STATE_DOWNLOAD a caller lacks for a read of a stack's state, which
// lets a run read another stack's state as its stack, never its own; ORGANIZATION_ADMIN is never an account's to
// grant and AUTHENTICATED is any principal of the account. Reachable is
// every space where Authorize allows an action, for list filters, and
// Explain every grant reaching a space with its source and binding.
// Holders is, for the grant views, each user, group, API key or stack
// whose own bindings reach a space with the grants they give there, by
// the rule Explain applies to each binding; a user's or a key's grants
// through its teams' groups are Explain's of it with its teams, which
// Service.ExplainEach answers for principals other than the caller.
//
// Service holds one snapshot per account, built on first use, and
// implements accessapi.Authorizer. Drop forgets an account's snapshot on
// its authz:<account> message, Flush forgets them all after a Resync,
// and Refresh drops each one whose account's version moved, for a lost
// message; a load that a drop overtakes is used once and not kept. A
// refusal of Authorize, Holds or Admin, and a view of a space the
// snapshot lacks, read the account's version first and rebuild the
// snapshot when it has moved, as the grant or space it misses may have
// been committed on another replica whose message has not arrived; an
// allowed decision reads no version. A run principal holds no grant until
// its stack and home space reach the principal.
//
// ref: decision 0007
//
// # Input and output
//
// None: a Store reads the rows, which the access domain's postgres adapter
// implements.
//
// # Dependencies
//
// It imports accessapi for the action catalogue and the Authorizer port,
// the binding and role packages, internal/kernel and the standard
// library. The access domain's postgres adapter, root and holder package
// import it.
package authz
