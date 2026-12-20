// Package status is infraweave-lab status: it reports a cloud capability
// profile's result as a commit status, cloud/<hosting-environment>/<capability
// profile>, which infraweave-lab changed reads as the profile's last pass.
//
// A status is a claim about a commit, so Post posts success only for a
// whole capability profile that passed and whose deployment was cleaned up:
// Passed is true, and the cleanup of the deployment it ran on is recorded
// clean. That cleanup is the result's own Cleanup and CleanupError, or, for
// a profile of a whole cloud run, those of the run directory's result.json,
// since one teardown ends the deployment every profile ran on. A
// capability profile of the bootstrapped cloud resources, which the
// catalogue names by the result's CapabilityProfile, runs on one-time
// cloud resources and provisions nothing, so its result alone decides
// its status. A run that selected fewer gherkin feature scenarios than its
// capability profile's file (Result.Narrowed) proves less than a status
// says, so Post posts nothing for any entry and fails naming what
// narrowed it. Whatever it cannot read, it posts nothing for.
//
// ref: decision 0016
//
// # Input and output
//
// It reads the result.json of --result, or the run directory's result.json
// and each profiles/<capability-profile>/result.json, and GITHUB_SERVER_URL,
// GITHUB_REPOSITORY and GITHUB_RUN_ID; runs gh api --method POST once for
// each status through the command runner it is given; and prints one line
// for each status posted. It changes nothing else.
//
// # Dependencies
//
// cobra for the command, whose settings infraweave-lab loads, and
// internal/devtools/lab's command runner and journal, for result.json's
// format, and test/lab/capabilityprofile for which capability profiles
// provision nothing.
package status
