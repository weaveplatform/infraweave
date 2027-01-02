// Package retention deletes state. As the stacks domain's StackGuard, a stack's
// delete enqueues PurgeKind in its transaction; Purge deletes a stack's or a
// deleted account's state PurgeBatch rows at a time, handing each version's
// object to port.Objects in the transaction that deletes its row. Retain,
// RetentionKind's pass, deletes the same way each version a newer version of
// its workspace replaced more than the retention ago, walking them once in the
// order of their accounts and IDs, but never a workspace's current version or a
// version whose run has not ended; a retention of 0 keeps every version.
//
// # Input and output
//
// Service deletes rows through port.Store and objects through port.Objects, and
// enqueues jobs through port.Jobs.
//
// # Dependencies
//
// It imports internal/kernel, internal/platform/{objectstore,queue,tx},
// state/core's model and port, and the runs and stacks domains' api.
package retention
