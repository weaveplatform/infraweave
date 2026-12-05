// Package main provides the verification-only infraweave-lab command.
//
// # Input and output
//
// Subcommands write batch TLS fixtures, validate the dedicated App's setup attestation, write a new
// owner-only setup file, restore owned hook journals, supervise a pinned
// short-lived tunnel, and hash a password read on standard input for an
// organization's break-glass credential or a Dex static user. Operational
// errors contain no credential values.
//
// # Dependencies
//
// The command uses cobra, test/deps and the infraweave-lab packages under
// internal/devtools/lab that serve the same commands: tunnel, githubapp,
// pki and password. It owns signal cancellation; resource cleanup remains
// bounded and an unsuccessful restore or established tunnel is a failure.
package main
