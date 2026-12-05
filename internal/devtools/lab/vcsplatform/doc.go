// Package vcsplatform is the vcs platform: the dockerservices platform
// whose deployment manifest also carries the vcs section, which the vcs
// suite's scenarios reach a live VCS provider through. The section comes
// from the VCS lab file the run's --vcs names: the public URL the
// provider delivers webhooks to, the listen address behind it, the hook
// journals' directory, the provider's applied Terraform root and, for
// GitHub, the App's hook parking. Applying the provider's root, seeding
// its repositories and opening the webhook path happen before the run,
// where the file is written.
//
// New returns the platform; File reads a VCS lab file strictly and
// validates its section as a manifest does, so Preflight refuses a bad
// file before anything is applied.
//
// ref: decision 0016
//
// # Input and output
//
// File reads the VCS lab file, at most 64 KiB. Everything else is the
// dockerservices platform's.
//
// # Dependencies
//
// internal/devtools/lab/dockerservices for the platform it extends and
// test/lab/deployment for the vcs section and its validation.
package vcsplatform
