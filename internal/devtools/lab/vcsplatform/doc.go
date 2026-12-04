// Package vcsplatform owns the Go VCS suite's per-run provisioning and cleanup.
//
// # Input and output
//
// It takes a provider and owned run directory and writes the repository state,
// deployment manifest, acceptance evidence and coverage.
//
// # Dependencies
//
// It uses Terraform, a VCS provider fixture and the Docker services platform.
// Its Terraform stages apply the provider roots from isolated directories.
// Credentials stay in private inputs and are excluded from published evidence.
package vcsplatform
