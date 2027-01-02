// Package lock takes, releases and breaks workspaces' shared and exclusive
// locks, one caller at a time under the workspace row's lock. A lock that
// cannot be taken or released answers a Conflict naming the holder. A lock
// released from under another run is recorded as broken, with an audit entry,
// so that run's own release of it answers a Conflict naming no holder; a run's
// locks and their broken records go once it ends. UnlockWorkspace and
// UnlockStack release every lock on one workspace or on each of a stack's.
//
// # Input and output
//
// Service reads and writes locks and audit entries through port.Store, in
// transactions it opens.
//
// # Dependencies
//
// It imports internal/kernel, internal/platform/{audit,tx} and state/core's
// model, port, stackaudit and workspace.
package lock
