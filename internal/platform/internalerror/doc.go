// Package internalerror is how every domain reports that infraweave failed
// at something nobody is waiting for: a call to another system, a policy
// evaluation or the sending of a notification. A report is an event, which
// the events domain puts in the account's inbox and hands its notification
// policies.
//
// ref: decision 0015
//
// # Input and output
//
// Append takes a Report and appends one internal_error event through the
// Outbox it is given, in the transaction on the context, so the report
// exists exactly when the change it belongs to does. Kind, Version and
// Schema are the event's contract, which Register adds to the outbox's
// kinds. Cause.InboxOnly tells the errors that notification policies never
// read. It logs nothing.
//
// # Dependencies
//
// It imports platform/outbox and internal/kernel. The policies, vcs, cloud
// and events domains report through it, and the events domain reads it.
package internalerror
