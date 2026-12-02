// Package repofiles is how tests read files: Read, Open, FS and Walk
// stand in for os.ReadFile, os.Open, os.DirFS and filepath.WalkDir, which
// forbidigo rejects in _test.go files, and Root returns the module root.
// A relative path is relative to the module root, not to the test's
// package directory.
//
// Each read of a repository file outside the calling package is recorded
// when INFRAWEAVE_TEST_READS names a directory, so that the selection plan
// knows which packages a non-Go file selects. The calling package is the
// test binary's starting working directory, which go test sets to the
// package's directory. A read inside that directory, testdata included,
// is not recorded, since a change there selects the package anyway; nor is
// a read outside the module, such as of t.TempDir(). A read under a
// subdirectory that holds a package of its own is recorded, as that
// subdirectory's files belong to the other package. Walk, and a directory
// listed through FS, record the directory, so a file added under it later
// selects the walker. The module root itself is never recorded, as the
// read map cannot name it.
//
// Merge turns the recorded lines into the read map, reads.json, in the
// format docs/testing/unit.md defines: schema 1, the commit, and for each
// package directory the files its tests read and the directories they
// walked, a directory under another listed one left out.
//
// ref: docs/testing/unit.md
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
