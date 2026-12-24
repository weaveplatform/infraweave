// Package githubapp owns the GitHub lab's dedicated App: the webhook
// secret derived from its key, the readiness its operator records after
// the one-time setup, and the leases that point its hook at one run's
// integration and restore it.
//
// DeriveAppKey derives the webhook secret and the public readiness
// fingerprint from the App's ID and private key with HKDF-SHA256; a
// formatted AppKey never shows the secret. WriteAppSetup writes the secret
// to a new private file and prints only public metadata. Check reports,
// naming the variable at fault, whether the App is ready for a run.
// LeaseHook points the App's hook at a run's integration after journaling
// how to restore it; Restore and RestoreHook put it back, verifying every
// changed property, and RestoreAll resumes every journal a failed run
// left. Park parks the hook without a journal, reading it back. The App
// client is also Installations: whether the App is installed on an
// organization, and on which repositories. InstallationTokens mints
// the tokens the lab opens and comments on pull requests and reads check
// runs with, for one repository. A PATCH never carries a
// secret, so GitHub's established secret stays.
//
// # Input and output
//
// The App's ID and private key are arguments; Check reads
// LAB_GITHUB_APP_ID, LAB_GITHUB_APP_PRIVATE_KEY, LAB_GITHUB_HOOK_READY and
// LAB_GITHUB_HOOK_PARKED_URL through the getenv it is given. The secret
// file and the cleanup journals are created new and readable by their
// owner alone. Only the hook clients reach the network: the App's hook
// configuration, its organization installation and that installation's
// tokens on the GitHub API, with the App's JWT. Errors name what failed,
// never a credential or a provider response, but a refused token's says
// GitHub's status, message and error codes.
//
// # Dependencies
//
// go-github and ghinstallation for the App's hook configuration and
// internal/platform/private for the owner-only files.
package githubapp
