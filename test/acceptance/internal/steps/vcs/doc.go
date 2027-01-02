// Package vcs holds the acceptance steps of features/vcs: sources and the
// VCS integrations of each provider. Each provider's steps are a
// harness.Fake that starts its stand-in when the scenario's tags name it:
// Gitea from test/deps for @vcs, serving HTTPS under the run's CA, and
// in-process fakes for @github, @gitlab, @bitbucket-cloud,
// @bitbucket-data-center and @azure-devops, whose certificates the servers
// trust through vcs.ca_file. The @vcs-provider-integration scenarios reach
// the real providers the scheduled vcs-provider-integration job provisions
// instead.
//
// The Git repository steps seed and read a scenario's repositories on a
// sourceHost: Gitea on the local machine, and on a deployment whose
// manifest has a sources section the run's private GitHub repository,
// where each scenario repository is an orphan branch named for the
// scenario's prefix and the scenario's stacks reach it through the test
// GitHub App, created once per scenario as an integration of the
// scenario's space and deleted, with every branch, after it.
//
// # Input and output
//
// It sends requests to the scenario's servers through pkg/sdk, creates
// repositories and commits on Gitea and the fakes, and seeds and reads the
// servers' database through SQL. The lab steps read the provider and
// repositories the vcs-provider-integration job names in labrepo's variables.
// The GitHub sources read the run's repository from the deployment
// manifest's sources section and the App from LAB_GITHUB_APP_ID and
// LAB_GITHUB_APP_PRIVATE_KEY, and push as x-access-token with
// LAB_GITHUB_ADMIN_TOKEN, the organization's admin token, sent as a Git
// request's Authorization header alone.
//
// # Dependencies
//
// It builds on harness.World and test/deps. The fakes are vcs/adapters/github/githubfake,
// vcs/adapters/gitlab/gitlabfake, vcs/adapters/bitbucketcloud/bitbucketcloudfake, vcs/adapters/bitbucketdc/bitbucketdcfake and
// vcs/adapters/azuredevops/azuredevopsfake, and vcs/adapters/labrepo reads the lab's variables. The
// GitHub lab's App hook leases and the sources' webhook secret come from
// test/lab/githubapp, and the sources' Git pushes from test/lab/vcslive.
package vcs
