// Package buildinfo carries the version metadata of the binary: Version,
// Commit and BuildDate, and Provenance, the log attributes of the build.
//
// The values are injected with -ldflags -X (see LDFLAGS in the Makefile).
// Release builds set all three; a plain `go build` reports "devel" and empty
// values.
//
// # Input and output
//
// None at run time: the values are fixed by the linker.
//
// # Dependencies
//
// It imports crypto/fips140 for Provenance. internal/app reads it for
// infraweave version and the start line every server mode logs, the tools/
// commands for their own version flags, and the worker controller logs the
// same start attributes; the agent process modes may read it too (repo
// layout, agent-isolation).
package buildinfo
