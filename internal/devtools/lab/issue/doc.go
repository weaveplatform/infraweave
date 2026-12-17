// Package issue is infraweave-lab issue: the one open issue that tracks a
// scheduled job's failures. The first failure opens an issue of the given
// title, and each later one comments on it, until a person closes it.
//
// Body renders a run's result.json as the issue's text: the capability
// profile and version control provider, the commit, the Actions run, and each phase that failed with
// the first line of its error. File finds the open issue whose title is
// the title exactly, and comments on it or opens one.
//
// ref: decision 0016
//
// # Input and output
//
// It reads the run's result.json and the run's GITHUB_SERVER_URL,
// GITHUB_REPOSITORY and GITHUB_RUN_ID; runs gh issue list, comment and
// create through the command runner it is given, the body on standard
// input; and prints the issue's URL as gh does. It changes nothing else.
//
// # Dependencies
//
// cobra for the command, whose settings infraweave-lab loads, and
// internal/devtools/lab's command runner and journal, for result.json's
// format.
package issue
