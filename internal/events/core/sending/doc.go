// Package sending renders each recorded notification, hands it to its sink
// and records how that went.
//
// # Input and output
//
// Deliver takes a claimed events.deliver job, whose payload is the
// delivery's key. It settles the delivery as delivered, failed or skipped,
// the last two with a reason, and completes the job in one transaction.
// A failure becomes an internal_error event with the cause delivery, which
// no notification policy reads. An internal error's own entry whose rule
// fails is recorded in the error's own words, and its delivery still counts
// as failed. The time each sink took and each outcome are metrics.
//
// # Dependencies
//
// It imports the domain's port contracts, internal/kernel and
// platform/internalerror, queue and tx. The domain's root binds the sinks, the
// renderer and the store.
//
// ref: decision 0015 § "Delivery guarantees"
package sending
