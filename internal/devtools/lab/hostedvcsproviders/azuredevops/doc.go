// Package azuredevops is Azure DevOps as a provider of the vcs platform:
// the test project's repositories in the test organization, which the run's
// root creates with a personal access token, and the project's service
// hook subscriptions, which deliver its webhooks.
//
// Azure DevOps keeps a deleted repository in the project's recycle bin,
// where its name stays taken: Sweep deletes and purges run repositories a
// day old and purges those a day old in the bin, and Remaining reads back
// the run's repositories, purges what the destroy left in the bin, and
// deletes each subscription that delivers to the run's public URL.
//
// # Input and output
//
// It reads the LAB_AZURE_DEVOPS_* variables Spec lists, and calls the
// Azure DevOps REST API, version 7.1, over HTTPS with the token.
//
// # Dependencies
//
// internal/devtools/lab/hostedvcsproviders for the provider contract and its API
// calls.
package azuredevops
