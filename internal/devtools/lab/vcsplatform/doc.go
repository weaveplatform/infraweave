// Package vcsplatform owns the Go VCS suite's per-run provisioning and cleanup.
// Its Terraform stages apply the provider roots from isolated directories.
// Credentials stay in private inputs and are excluded from published evidence.
package vcsplatform
