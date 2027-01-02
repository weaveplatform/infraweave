// Package inbox keeps an account's notification inbox: what went wrong
// while infraweave talked to other systems, and what notification policies
// put there.
//
// # Input and output
//
// Service is the sink of inbox deliveries. Deliver turns a delivery into an
// Entry, whose text comes from the policy's rule or, where the rule says
// nothing, from the event itself. Recording it adds to an open entry of the
// same problem with the same text, or opens another, and appends a
// notification_created event in the same transaction. Search, Suggest and
// Count read the entries, and Counts how many concern each entity of a page
// of stacks, policies, worker pools or integrations. Dismiss, DismissGroup
// and DismissAll close entries and record who did on the audit trail. Prune
// removes entries whose last occurrence is old.
//
// # Dependencies
//
// It imports the domain's port contracts and router, the access, registry, runs and
// stacks APIs for what an event concerns and its name, internal/kernel and
// platform/internalerror, outbox and queue. The domain's root binds the store.
//
// ref: decision 0015 § "Inbox"
package inbox
