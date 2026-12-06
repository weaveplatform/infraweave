// Package buildinputs makes Go's test cache key a test on the files of a
// program the test builds and runs.
//
// Go's test cache replays a package's result while its test binary, the
// files the test process opened or stat'd and the variables it read are
// unchanged. A test that builds a program with go build and runs it also
// depends on every file of the main module that build compiles or embeds,
// and the test binary need not link those packages: a change to one of
// them would leave the cache replaying a result the old program gave.
// Args lists the build's packages with go list -deps, and Stat stats,
// from the test process, each main-module file they compile or embed and
// the main module's go.mod and go.sum, so the test log records them and
// a change to any of them runs the test again. A stat records the file's
// size and modification time, which CI sets to a time derived from the
// file's content.
//
// # Input and output
//
// Stat reads go list's JSON from a reader and stats the files it names;
// it reads no file's contents and writes nothing.
//
// # Dependencies
//
// The standard library alone. The caller runs go list with Args.
package buildinputs
