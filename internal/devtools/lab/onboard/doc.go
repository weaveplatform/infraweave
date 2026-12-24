// Package onboard creates and removes a deployed platform's test
// organizations through the platform's public HTTP API, as a customer
// would: the platform's database is never touched.
//
// Onboard takes an operator token, creates the run's organization with a
// break-glass credential, registers the run's identity provider (Dex)
// through the break-glass session and enables it by signing its test user
// in, claims the primary account, AccountSlug, for that user, creates the
// second account, OtherAccountSlug, and, in the primary account's
// session, one run space under the top space, named for the run's owner,
// that inherits nothing. It mints the worker-pool controller's key and the
// gherkin feature scenarios' tenant keys: accountAdmin and noRole in the
// primary account, otherAccount in the second, and otherOrg in a second
// organization onboarded the same way. With Config.PrivateWorkers
// set, both go onto the Enterprise tier with billing on as soon as they
// exist, the primary organization alone is granted a private-workers limit of
// that value, which Offboard revokes before it deletes the organization,
// and a third organization, onboarded the same way on the Business tier
// with no grant, holds the businessAdmin key. Its Record, journaled as it
// grows, holds slugs and IDs only, and Evidence is the part a capability
// profile run publishes. Offboard signs the test user in again and, in each account,
// lists every kind that keeps a space from being deleted, and the spaces,
// hands Config.RecordLeftovers those in the run space or below it and those
// whose names carry ScenarioPrefix or RelyingPartyPrefix, deletes them, the
// stacks and modules before what they use, then the run space and every
// key, then has the operator delete each organization, reading each deletion back
// as 404; it skips what a half-finished onboarding never created, counts
// what is already absent as done, and fails with ErrLeftovers, once
// everything is gone, when it found any leftover. WaitReady waits for the platform's and the provider's discovery
// documents through verified TLS. Leftovers exchanges a key file's key
// and lists the spaces below the run space, and the same kinds in or below
// it, whatever their names: what a gherkin feature scenario's cleanup left
// behind. The run's own worker pools, which carry no scenario's name, are
// left out of both.
//
// Redirects are never followed implicitly: each hop is checked to stay on
// the platform or the provider, and the provider must return to the
// platform's callback. A read that never got an answer is sent again; a
// request whose host did not resolve or refused the connection is sent
// again whatever its method, for as long as resolvers may cache the
// platform's hostname as absent.
//
// # Input and output
//
// Requests go to the Platform's public URL and its identity provider's
// issuer, through pkg/client's generated API and operator clients for the
// platform's API, over connections Config.Dial opens when it is set: an
// issuer named for a host only the platform's network resolves is reached
// at an address of the caller's choosing, and TLS still verifies its name.
// Onboard creates each key as <name>.json, mode 0600, in the directory it
// is given, and Leftovers reads one such file. Offboard writes nothing
// itself: Config.RecordLeftovers receives the leftovers it found, each as
// its kind, its name and its account. A Refused error names the step and the HTTP status or the kind
// of transport failure, never a host, URL, body or secret; a refused
// deletion's also carries the detail of the platform's problem answer,
// as one bounded line. Progress
// receives step names alone.
//
// # Dependencies
//
// pkg/client/api and pkg/client/operator for the platform's API,
// internal/devtools/lab/journal for the owner's short ID,
// golang.org/x/net/html for the provider's sign-in form, and the standard
// library. test/deps for the deployment manifest's platform section.
package onboard
