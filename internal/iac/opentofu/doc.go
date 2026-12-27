// Package opentofu is infraweave's knowledge of OpenTofu as a stack's
// vendor: Kind, the vendorConfig member that holds its settings, and
// ValidateSettings, which checks them when a stack is written so that a
// setting OpenTofu would refuse fails the write rather than the stack's
// first run. CheckFeatures answers which OpenTofu features the releases a
// version constraint admits support, and the release that has each.
//
// # Input and output
//
// None. It checks JSON in memory.
//
// # Dependencies
//
// It imports the standard library, internal/kernel for the field errors,
// internal/iac/version for the lowest release a constraint admits, and the
// settings checks it shares with terraform. internal/iac registers it.
package opentofu
