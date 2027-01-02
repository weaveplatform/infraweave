// Package imports makes the state versions a person asks for: the import of a
// state file they uploaded, and a rollback to an earlier version. Upload stores
// a state file, sealed, in the uploads store under its account, object ID and
// the subject that asked, once: a second upload answers ErrUploaded. An import
// reseals it into the default workspace as a new version marked imported by the
// caller, whatever the current version holds, under the upload's row lock so
// one import alone consumes it, then deletes the upload. It takes a plain state
// of format version 4 or OpenTofu's client-encrypted envelope, and refuses any
// other as a *kernel.Invalid. Created does so at a stack's creation, after
// opening its default workspace; Import does so later, in one transaction that
// locks the stack's row FOR UPDATE, refusing as a *Blocked a stack that keeps no
// managed state, one whose lock the caller does not hold, and one with a tracked
// run, task or destroy run under way. Rollback refuses the same stacks, then a
// version the default workspace lacks, as ErrNoVersion, and the current version,
// as a *Blocked; it reseals the target as a new version that copies its run,
// serial, lineage and import. Both record the caller on the audit trail.
//
// # Input and output
//
// Service reads and writes versions and audit entries through port.Store, and
// contents through port.Objects, in the uploads and states stores.
//
// # Dependencies
//
// It imports internal/kernel, internal/platform/{audit,objectstore,tx},
// state/api, state/core's model, port, stackaudit, version and workspace, and
// the access, runs and stacks domains' api.
package imports
