// Package repofiles is how tests and test-support code read files: Read,
// Open, FS and Walk stand in for os.ReadFile, os.Open, os.DirFS and
// filepath.WalkDir, which forbidigo rejects in _test.go files, under test/
// and in packages whose name ends in test, and Root returns the module
// root.
// A relative path is relative to the module root, not to the test's
// package directory.
//
// When INFRAWEAVE_TEST_READS names a directory, each read of a module
// file outside the calling package is recorded. The calling package is the
// test binary's starting working directory. A read inside that directory,
// testdata included, is not recorded, nor is a read outside the module,
// such as of t.TempDir(). A subdirectory that holds a package or module of
// its own is outside the calling package. Walk, and a directory listed
// through FS, record the directory. A listing of the module root records
// ".", which stands for the names directly at the root and not the tree
// below; a walk of the root therefore also records each top-level
// directory it enters. A file read never records the root.
//
// Merge turns one recording directory's lines into a Map: schema 3, the
// commit, and for each package directory the files its tests read and the
// directories they walked, which the read map, reads.json, takes as one
// recording job's source.
//
// ref: docs/testing/go-unit-tests.md
//
// # Input and output
//
// The readers read the files they are given. With INFRAWEAVE_TEST_READS
// set to an absolute directory, each test binary appends JSON lines of
// {package, path, kind} to one file of its own there; without it they
// write nothing. Merge reads such a directory and returns the map. Nothing
// here touches the network.
//
// # Dependencies
//
// The standard library alone. It imports nothing of internal/ or of the
// acceptance suite, so that the tests of every package may import it.
package repofiles
