// Package sourcetest is the contract suite every port.Source passes.
//
// ref: decision 0016
//
// Check resolves a branch, an annotated tag and a SHA that is no ref's
// tip, reads a file at a commit and at a branch, lists the paths two
// commits differ in, and checks that an unknown ref, SHA, repository,
// path and base are port.ErrNotFound and that the source URL is set. Run
// fails a test with every clause Check reports broken. Repository
// describes what the repository under test holds, and Lab what a
// repository holds once labrepo's history is pushed to it. Tags checks
// that a port.Tagger lists a repository's tags with their commits, no more
// than its limit, and refuses a repository its host lacks.
//
// For the vcs suite, LabEnv reads the lab a provider's TestE2E test runs
// against, failing the test when a variable is unset; Reads and Scope
// check which repositories the server's fetch credential may fetch, the
// way git does; and ServerFetch checks that the server's fetch with it
// packs a run's source archive of a commit whose .git names no remote
// and that holds no byte of the credential.
//
// # Input and output
//
// It reads through the Source under test and writes nothing. Failures are
// errors wrapping ErrContract, reported on the testing.T by Run. Reads
// sends one GET for a repository's smart-HTTP ref advertisement.
// ServerFetch reads the archive the port.Archiver under test writes to
// memory.
// LabRoots reads the lab's CA file through internal/platform/testkit/repofiles.
//
// # Dependencies
//
// It imports the standard library, the domain's port package, labrepo
// and internal/platform/testkit/repofiles. The providers' tests run it; no production code
// imports it.
package sourcetest
