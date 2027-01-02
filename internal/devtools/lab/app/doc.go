// Package app is infraweave-lab's app command: the operator's one-time
// setup of the GitHub provider's dedicated App, the check a run makes before it
// provisions anything, and the restore of every hook a failed run left
// leased, from its journals or, when none survive, by parking it.
//
// NewCommand returns app with its secret, check and restore subcommands,
// each a call into test/lab/githubapp. Every error a subcommand returns is
// scrubbed of the App's credentials and the webhook secret they derive.
//
// # Input and output
//
// The settings come from the load function NewCommand is given: the app
// section of infraweave-lab's configuration. The App's credentials come
// from the environment alone, through getenv: secret and restore read the
// App ID and private key from INFRAWEAVE_TEST_VCS_USER and
// INFRAWEAVE_TEST_VCS_TOKEN, and check reads LAB_GITHUB_APP_ID,
// LAB_GITHUB_APP_PRIVATE_KEY, LAB_GITHUB_HOOK_READY and
// LAB_GITHUB_HOOK_PARKED_URL; restore --parked reads LAB_GITHUB_APP_ID,
// LAB_GITHUB_APP_PRIVATE_KEY and LAB_GITHUB_HOOK_PARKED_URL. secret
// writes a new private file and prints public metadata; restore reaches
// the GitHub API through the client hooks builds.
//
// # Dependencies
//
// cobra for the commands, test/lab/githubapp for the App,
// internal/devtools/lab/evidence to scrub errors and internal/vcs/adapters/labrepo
// for the variables that name the provider to the tests.
package app
