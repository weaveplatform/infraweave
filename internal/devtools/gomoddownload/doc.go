// Package gomoddownload tests the CI script that downloads Go modules.
//
// # Input and output
//
// The tests execute the checked-in script with temporary stub commands and
// inspect their recorded calls.
//
// # Dependencies
//
// The fixtures require Bash and use test/repofiles to read the script.
package gomoddownload
