// Package graph is the main module's import graph as the test selection reads it:
// every package's directory, the files whose change changes it, its own
// and its tests' module imports, the cryptographic packages either imports
// directly, and the kinds of test it declares. Load
// runs go list -deps -test once for each of linux, darwin and windows and
// joins the results, so a file any of them builds, or that build tags
// exclude everywhere, counts as its package's. Links walks a binary's or a
// test binary's closure, keeping the importer of each package so Chain can
// print the path, and Owner maps a repository path to its package.
//
// # Input and output
//
// Load runs go list in the module root and reads the package's test files
// to find their TestUnit, TestAcc and TestE2E functions. A go list failure
// or a package with an error returns ErrList. Nothing is written.
//
// # Dependencies
//
// The standard library and the go command on PATH.
package graph
