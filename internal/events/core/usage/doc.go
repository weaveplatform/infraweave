// Package usage assesses once a day how many workers each account keeps
// busy, and raises an event when that reaches the threshold of the
// installation's limit.
//
// # Input and output
//
// Assess reads each account's sampled minutes of the calendar month to
// date and compares their percentile with the limit. It saves the
// assessment and, on the first day at or above the threshold, appends a
// worker_usage event in the same transaction. Without a limit it does
// nothing.
//
// # Dependencies
//
// It imports the domain's API and port contracts, the workers API,
// internal/kernel and platform/outbox. The domain's root binds the samples, the
// store and the outbox.
//
// ref: decision 0015 § "One event model"
package usage
