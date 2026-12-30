// Package releases serves short release indexes, so that a test of a whole
// infraweave does not depend on the vendors' own.
//
// # Input and output
//
// Serve starts a server on this machine and answers the vendors section of
// a server's configuration that reads it. Each index lists one release: the
// Terraform and OpenTofu that test/deps names, which the runner images
// have, and a Terragrunt.
//
// # Dependencies
//
// test/deps for the versions, and chi.
package releases
