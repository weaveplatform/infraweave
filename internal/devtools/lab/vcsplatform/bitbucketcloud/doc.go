// Package bitbucketcloud is Bitbucket Cloud as a provider of the vcs
// platform: the lab workspace's repositories in its lab project, which
// the run's root creates with an Atlassian API token.
//
// Sweep follows the workspace's pages of lab repositories, refusing a next
// page on another host, so the token is sent to the API alone; Remaining
// reads back the run's two by slug. The repositories' hooks go with them.
//
// # Input and output
//
// It reads the LAB_BITBUCKET_* variables Spec lists, and calls the
// Bitbucket Cloud REST API over HTTPS with basic authentication.
//
// # Dependencies
//
// internal/devtools/lab/vcsplatform for the provider contract and its API
// calls.
package bitbucketcloud
