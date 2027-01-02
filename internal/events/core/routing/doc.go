// Package routing hands each event to the notification policies of its
// space and records one delivery for every rule they return.
//
// # Input and output
//
// Consume takes a run_updated, module_version, internal_error or
// worker_usage event and its claimed events.consume job. In one transaction
// it evaluates the policies, records their rules, enqueues a delivery job
// for each and completes the job. A run that changed its state also goes to
// each enabled webhook of its stack or module, whatever the policies say, and to
// each chat channel that has a message about the run. A
// pull request rule is a delivery for each open pull request it names in the
// repository of the event's own stack or module, and a skipped one when it
// names none. An internal error always has a delivery to
// the inbox, which the first inbox rule changes, and one that a delivery or
// a notification policy caused has nothing else.
//
// # Dependencies
//
// It imports the domain's port contracts, the webhooks core, the policies, runs, registry, vcs and
// access APIs, platform/expr, internalerror, outbox, queue and tx. The domain's root
// binds the evaluator, the readers and the store.
//
// ref: decision 0015
package routing
