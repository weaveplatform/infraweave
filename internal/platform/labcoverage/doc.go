// Package labcoverage transfers Go coverage counters from instrumented lab processes.
//
// # Input and output
//
// Write emits a tar archive of the current process's coverage metadata and
// counters. Store validates an archive and retains it for go tool covdata.
//
// # Dependencies
//
// The package uses Go's runtime coverage API and the standard library.
package labcoverage
