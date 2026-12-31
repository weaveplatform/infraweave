// Package releasecheck is infraweave-lab release-check: it passes
// release-please's pull request only when the pull request changes
// release-please's files alone and its base commit carries a passing commit
// status for every capability profile of the cloud hosting environments.
//
// # Input and output
//
// Settings hold the pull request's base and head commits and its head
// branch. The changed paths come from git, the required statuses from the
// checkout's capability profile catalogue, and the base commit's statuses
// from GitHub. The verdict is Markdown, one line for each status with the
// run that posted it, for the job summary. A changed path that is not
// release-please's, or a status that is absent or did not pass, is an error
// that names each one and the command that runs the capability profiles.
//
// # Dependencies
//
// Test selection names release-please's files and branch, the capability
// profile catalogue the profiles, and the caller supplies git and gh.
package releasecheck
