// Package modulesmanifest reads the registry modules an initialization
// resolved from the manifest Terraform and OpenTofu write, so a run
// reports which module versions its stack uses. Every registry's modules
// are read: the server decides which are its own.
//
// ref: decision 0014 § "Module versions"
//
// # Input and output
//
// Resolved takes a run's working directory and answers the source address
// and version of each registry module in its
// .terraform/modules/modules.json, once each and without a submodule's
// path; none when the directory holds no manifest, and an error naming
// the file when it cannot be read.
//
// # Dependencies
//
// The standard library.
package modulesmanifest
