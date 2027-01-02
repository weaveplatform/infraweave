// Package consumer records which module versions each stack uses and
// consumes. A stack uses what its latest initialized tracked run resolved,
// and consumes the same while that run waits, works or has finished. A run
// that ends otherwise returns what the stack consumes to the versions of
// its last finished run, and leaves what it uses.
//
// # Input and output
//
// Service takes the registry modules a run's initialization resolved, as
// source addresses and versions from any registry, keeps those that name
// a version of this registry the stack's account may consume, and drops
// the rest without failing the report. It answers the versions each stack
// uses, for the modules the caller reads, and a version's consumers: how
// many stacks of any account consume it, and which of the caller's
// account's the caller reads.
//
// # Dependencies
//
// It imports the registry's port, version and sharing packages, the
// access, runs and stacks api packages and internal/kernel.
package consumer
