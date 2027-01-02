// Package workspace opens, finds and searches the workspaces of stacks'
// states. Open holds the stack and makes the workspace exist in the caller's
// transaction, so the stack's delete waits for the write and then deletes it
// with the stack. SearchWorkspaces and SuggestWorkspaces read the workspaces
// of the stacks in the spaces a caller may read, and SpaceOf resolves a
// workspace's ID to its stack's space.
//
// # Input and output
//
// Service reads and writes workspaces through port.Store, reads stacks
// through port.Stacks and the caller's spaces through port.Authorizer.
//
// # Dependencies
//
// It imports internal/kernel, internal/platform/tx, state/core/model,
// state/core/port and the access and stacks domains' api.
package workspace
