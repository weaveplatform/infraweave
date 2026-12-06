// Package gomoddownload tests the go-mod-download action's script,
// .github/actions/go-mod-download/download.sh, which make mod-download
// runs before CI builds from the module cache alone. Its tests run the
// script under bash with a stub go, which records each call and fails the
// way a dropped module proxy connection does, and a stub sleep, which
// records each delay rather than waiting. They check what the script
// downloads and in which order, how often and after which delays it
// retries, and the annotations and output it writes. The package has no
// code of its own.
//
// # Input and output
//
// The tests read the script, write a copy of it and the stubs to a
// temporary directory and run bash there. Nothing reaches the network.
//
// # Dependencies
//
// bash on the PATH, and test/repofiles to read the script.
package gomoddownload
