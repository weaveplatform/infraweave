// Package webhooks keeps the HTTP endpoints an account sends events to.
//
// # Input and output
//
// Service creates, changes, deletes, reads and searches named webhooks,
// which live in a space, and their secret headers. A Webhook holds whether
// it has a secret and the names of its secret headers, never their values:
// those go into the store sealed and only a sender reads them back. Every
// change checks that the caller may make it, runs in one transaction with
// its audit entry and holds the webhook's space. SpaceGuard refuses deleting
// a space a webhook lives in. Reach is the spaces a space takes entities
// from.
//
// # Dependencies
//
// It imports the access API, internal/kernel and platform/crypt. Assembly
// binds the store.
//
// ref: decision 0015 § "HTTP delivery"
package webhooks
