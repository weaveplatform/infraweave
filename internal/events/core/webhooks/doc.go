// Package webhooks keeps the HTTP endpoints an account sends events to.
//
// # Input and output
//
// Service creates, changes, deletes, reads and searches named webhooks,
// which live in a space, and their secret headers. A Webhook holds whether
// it has a secret and the names of its secret headers, never their values:
// those go into the store sealed and only a sender reads them back. A
// stack or module, the Owner, has webhooks of its own, which each change of
// its runs' state is sent to: Called lists the enabled ones, Reader shows
// them in the owner's view and OwnerGuard deletes them with it. Every
// change runs in one transaction with its audit entry and holds the
// webhook's space or owner; one to a named webhook checks that the caller
// may make it. SpaceGuard refuses deleting
// a space a webhook lives in. Reach is the spaces a space takes entities
// from.
//
// # Dependencies
//
// It imports the access, registry and stacks APIs, internal/kernel and platform/crypt. The domain's root
// binds the store.
//
// ref: decision 0015 § "HTTP delivery"
package webhooks
