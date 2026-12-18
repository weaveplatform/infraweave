// Package drift is infraweave-lab maps check, the check that the read map
// keeps up with main, which publish runs after each push.
//
// The test selection selects a pull request's Go tests, and through the features'
// test binary's entry every parallel job partition, from the read map
// publish takes from the landed pull request's run, so a read map that
// stops being published, or that leaves out a package, makes the test selection
// select too little without failing. Check takes the newest read map of
// HEAD or its first parents, or a directory holding one, and reports how
// much older its commit is than HEAD and each package of HEAD with
// TestUnit or native TestAcc tests that reads.json has no entry for. The
// command fails when either is a problem.
//
// ref: docs/testing/README.md
//
// # Input and output
//
// Check reads the repository through git and its packages through go
// list, and fetches the read map through gh unless --directory names it.
// The command prints the result as Markdown to standard output and writes
// nothing.
//
// # Dependencies
//
// cobra for the command; internal/devtools/lab/testselection's repo, graph and maps
// for the repository, the package graph and the read map's format and
// fetch.
package drift
