// Package bitbucketcloud is Bitbucket Cloud as a provider of the vcs
// platform: the test workspace's repositories in its test project, which
// the run's root creates with an Atlassian API token.
//
// Sweep follows the workspace's pages of run repositories, refusing a next
// page on another host, so the token is sent to the API alone; Remaining
// reads back the run's two by slug. The repositories' hooks go with them.
// Adopt names the run's repositories the workspace holds and the root's
// state lacks, which the root's next apply imports: the Terraform
// provider's read straight after a create can answer 404 and drop a
// repository Bitbucket Cloud has just made.
//
// # Input and output
//
// It reads the LAB_BITBUCKET_* variables Spec lists, and calls the
// Bitbucket Cloud REST API over HTTPS with basic authentication.
//
// # Dependencies
//
// internal/devtools/lab/hostedvcsproviders for the provider contract and its API
// calls.
package bitbucketcloud
