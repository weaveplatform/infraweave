// Package version writes and reads state versions. Write stores a version for
// a run that holds the workspace's exclusive lock under the write's ID, checked
// before the body streams and again as it commits. The body streams once,
// through a Content-MD5 check, skipped under fips140=only, and a Scanner of its
// top-level object, which identifies OpenTofu's client-encrypted envelope and
// keeps any serial and lineage, into its own sealed object. One transaction
// makes the object live, records the version and makes it current, unless its
// SHA-256 is the current version's. Read, Latest and Outputs read the current
// version, its metadata and its outputs; Download opens a version of a stack by
// ID, or answers ErrGone; SearchVersions reads a page of the default
// workspace's versions; and RolledBack reports the stacks whose current version
// is a rollback.
//
// # Input and output
//
// Service reads and writes versions through port.Store and their contents
// through port.Objects, in the states store.
//
// # Dependencies
//
// It imports internal/kernel, internal/platform/{objectstore,tx}, state/api
// and state/core's lock, model and port.
package version
