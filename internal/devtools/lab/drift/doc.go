// Package drift is infraweave-lab maps check, the check that the
// selection maps keep up with main, which publish runs after each push.
//
// The plan selects a pull request's tests from the maps publish takes from
// the landed pull request's run, so maps that stop being published, or
// that leave out a package or feature, make the plan select too little
// without failing. Check
// takes the newest maps of HEAD or its first parents, or a directory of
// them, and reports how much older their commit is than HEAD, each
// package of HEAD with TestUnit or native TestAcc tests that reads.json
// has no entry for, and each feature file of HEAD that features.json has
// no entry for. The command fails when any of these is a problem.
//
// ref: docs/testing/README.md
//
// # Input and output
//
// Check reads the repository through git, its packages through go list
// and its feature files from test/acceptance/features, and fetches the
// maps through gh unless --directory names them. The command prints the
// result as Markdown to standard output and writes nothing.
//
// # Dependencies
//
// cobra for the command; internal/devtools/lab/plan's repo, graph and maps
// for the repository, the package graph and the maps' format and fetch.
package drift
