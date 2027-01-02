// Package shipping sends an account's audit trail to the receivers it has
// set up, in order and without passing an entry over.
//
// # Input and output
//
// Sweep enqueues a job for every Line, an account's trail on its way to one
// receiver, that has something to send and whose wait is over. Ship, the
// job's handler, sends a Line's items after its cursor, a batch at a time,
// and moves the cursor only when the receiver took the batch. A failure is
// waited out, from 10 seconds doubling to an hour, in the cursor and not in
// the job, so that a restart loses neither the place nor the wait. What
// happens at the last attempt is the receiver's to say: Webhook records the
// failed delivery, reports it in the inbox and goes on.
//
// Items are the entries of the trail and, for a webhook that asks for them,
// the run state changes that Changed keeps of each run_updated event. The
// store places them under a lock of the account, which makes their order the
// one they were committed in: an entry that commits late ships late, and is
// never skipped. A batch sent by a server that stopped before it moved the
// cursor is sent again with the same delivery ID.
//
// Verify sends the entry a webhook's settings would record before they are
// saved, and Farewell the last entry of one that is switched off or deleted.
//
// # Dependencies
//
// It imports the calling and webhooks core, the access API, internal/kernel
// and platform/internalerror, outbox and queue. The domain's root binds the store and
// the sender.
//
// ref: decision 0015 § "Audit trail"
package shipping
