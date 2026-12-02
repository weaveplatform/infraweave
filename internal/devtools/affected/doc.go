// Package affected answers which packages' unit tests a change affects,
// so that a run can test those and no others. A wrong answer skips a test
// without a trace, so everything here fails one way: whatever it cannot
// tell selects every package.
//
// A changed file affects the package it belongs to, the nearest package
// at or above its directory, and every package that imports that one,
// directly or through others, test imports included. It also affects each
// package above it that embeds files. What the import graph cannot say is
// in the input map, .affected.yml at the module root:
//
//   - inputs name, for paths outside a package's directory, the packages
//     whose tests read them. Those packages run; their importers do not,
//     since reading a file is not building from it.
//   - treeReaders are the packages whose tests walk the whole repository,
//     which any change runs.
//   - documentation matches the paths no test reads.
//
// Every package runs when the change touches go.mod, go.sum, the Makefile,
// .github/, .golangci.yml, .testcoverage.yml, the input map or this
// package and its command; when a changed path is in no package, under no
// input and not documentation, which is also what a deleted package's
// files are; and when the base revision, the import graph or the input
// map cannot be read. An input is consulted before the documentation
// patterns, so a pattern as wide as **/*.md hides no file a test is known
// to read.
//
// Select is the selection, Run the command, and Report the comparison of
// a selection with a full test run: it does not hold when a package
// failed that the selection would have left out. CI's unit job writes
// that comparison to its summary while every package still runs.
//
// Reads and Plan.Unmapped keep the input map honest. Reads finds the
// paths the module's test files name, and Unmapped the ones that lead
// back to the reading package through neither the graph nor the map; the
// package's own test fails on any, as far as reading the test files
// tells. A path a test computes, or reads through a subprocess, is beyond
// it.
//
// # Input and output
//
// Load runs go list -deps -test -json ./... in the module, and so answers
// for the operating system and architecture it runs on. Changed runs git
// in the repository: the paths that differ between two revisions, a
// rename as both its paths, and what the working tree holds beyond the
// head. ReadMap reads the input map, strict YAML that refuses unknown
// keys. Reads parses the Go files of the module. Run prints the selection
// to standard output, the word all, the word none or one import path a
// line, and with -summary appends the comparison, as markdown, to the
// file named. Nothing touches the network.
//
// # Dependencies
//
// It runs the go and git commands, and imports go/ast and go/parser to
// read test files, doublestar to match patterns and yaml.v3 to read the
// input map. tools/affected runs it: make affected prints a selection,
// and the unit job of quality-gate.yml reports one on every pull request.
package affected
