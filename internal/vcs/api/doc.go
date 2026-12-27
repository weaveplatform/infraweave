// Package api is what other domains call of the vcs domain: Sources,
// which resolves a branch, a tag or a commit of a stack's repository to a
// Commit and deletes a run's source archive when the run ends;
// ErrRefNotFound when the repository lacks the ref. Feedback exposes only
// event kinds, target selection and transaction-bound job enqueueing to
// the events domain; its payloads carry identifiers rather than secrets.
// Comments finds the open pull requests of a stack's or module's own
// repository, and exposes queued, account-bound Upsert requests for
// notification delivery. VCS jobs perform provider updates; plan comments use
// run-based keys.
//
// # Input and output
//
// None; it declares types and an interface.
//
// # Dependencies
//
// It imports the standard library, internal/kernel and platform/outbox. The vcs domain's
// assembly implements Sources; runs calls it through a back edge that
// internal/app binds.
package api
