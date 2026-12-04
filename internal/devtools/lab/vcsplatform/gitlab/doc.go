// Package gitlab provisions a local GitLab CE fixture.
//
// # Input and output
//
// It issues a per-run certificate and produces temporary administrator credentials.
//
// # Dependencies
//
// It uses Docker, the lab PKI fixture and the pinned GitLab CE image.
package gitlab
