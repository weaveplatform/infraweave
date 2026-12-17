// Package github is GitHub as a provider of the vcs platform: the test
// organization's repositories, which the run's root creates with the
// organization administrator's token, and the GitHub App the product
// signs in as, whose one webhook the run leases from its parked URL and
// restores.
//
// Check requires the App's setup as infraweave-lab app check does and its
// live hook parked, through Parked: the one comparison of a live hook with
// its parked configuration, which a cloud run's preflight shares, failing
// with ParkInstruction, how a person parks it. Sweep pages the
// organization's repositories, and Remaining reads back the run's two by
// name. Section hands the gherkin feature scenarios the App's parking,
// and Restore parks the hook from the run's journals.
//
// # Input and output
//
// It reads the LAB_GITHUB_* and App variables Spec lists, and calls
// GitHub's REST API and the App's hook configuration over HTTPS.
//
// # Dependencies
//
// internal/devtools/lab/hostedvcsproviders for the provider contract and its API
// calls, and test/lab/githubapp for the App's setup and hook.
package github
