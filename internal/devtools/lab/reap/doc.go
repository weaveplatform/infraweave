// Package reap is infraweave-lab reap: it destroys what a cloud run left
// once nothing else will, and reads every cloud back. It names no cloud:
// every cloud arrives through a provider.Provider, and a provider that is
// also a provider.Reaper lists every owner's resources and deletes them.
//
// Reap reads one private identifiers file for every registered provider,
// and joins the owners the run-state store holds with the owners of every
// labelled resource a Reaper lists. For each owner, in order, it reads the
// run's journal from the store, takes the expiry from the journal or the
// latest one its resources carry (ParseExpiry also reads the label form of
// a cloud whose label values admit no colon), and the workflow run from
// the journal's label or its resources. The timing rule then decides,
// first match first: a run whose workflow run cannot be read fails and is
// not touched; one whose workflow run is active is skipped, whatever its
// expiry; one whose workflow run has ended is taken, even inside its TTL;
// one GitHub cannot find fails inside its TTL and is taken past it; one
// started outside a workflow is skipped inside its TTL and taken past it.
// An owner without a readable expiry is expired. InWorkflow tells a
// workflow run ID from the label of a run started outside one, and Runs
// reads a workflow run's status through gh.
//
// Taking an owner happens within one bound: when the store holds its
// journal, the run directory is resumed from the store and torn down as a
// resumed cleanup, which never offboards; then every resource an owner
// search lists that names exactly the owner is deleted in its provider's
// DeletionOrder; then every cloud is searched every ReadbackInterval until
// nothing names the owner or the bound ends. A cloud that cannot answer
// is never read as absent: the owner fails and that cloud's resources are
// unknown. Only an owner whose every step passed and whose readback found
// nothing loses its run state. A dry run decides and changes nothing.
//
// What a run owns outside the clouds arrives through Sweeper, which the
// package names no vendor for. Its leftovers add their owners to the
// candidates; an owner known only from leftovers has no journal and no
// workflow run, so it counts as started outside a workflow and expires
// MaxTTL after its newest leftover was created. The leftovers whose owner is
// exactly the owner taken are deleted after the teardown and the direct
// deletes, read back with the clouds, and the run state is deleted only once
// they are absent: the teardown's own deletion of it is held back. A sweeper
// that cannot list is recorded in the report, fails it, and never counts as
// an empty listing.
//
// The principals the product creates for integrations name no run's owner,
// so a provider that is also a provider.PrincipalSweeper sweeps them apart
// from the owners, once a reap, before any owner is taken. Its filter keeps
// what is not an integration's or not the runs', and reap's age bound keeps
// whatever was created less than MaxTTL before the reap started: no run
// lives longer, so an older principal outlived the run that created it.
// Each principal the filter admits is deleted and read back as absent
// within the bound, and the sweep is recorded under its cloud in
// reap.json, every deleted, kept and remaining principal with its reason.
// A listing or a delete that fails fails the report; a dry run lists what
// it would delete as remaining.
//
// A custom role that a run defined carries no label either, only a name that
// ends with the owner. A provider that is also a provider.RoleReporter lists
// them after the owners were taken, and one created more than MaxTTL before
// the reap started, of no active run, is recorded under its cloud and fails
// the report. The reaper never deletes one: its identity may not.
//
// The hosted VCS providers' run repositories name no owner either, only
// their creation time, so each VCSSweep runs once a reap, apart from the
// owners and within the bound: it deletes what its provider's own prefix
// and age rule admit and reads each deleted name back as absent. A sweep
// whose variables are unset is skipped and fails nothing; a listing, a
// delete or a readback that fails, or a name that still answers, fails
// the report. A dry run lists what each would delete as remaining. Each
// sweep's secrets are redacted from both records.
//
// # Input and output
//
// Reap reads the identifiers files, the run-state store's owners and
// journals, each cloud's labelled resources and the checkout's HEAD
// through git; runs gh api for each workflow run's status, with GH_TOKEN
// and GH_REPO; through a taken owner's teardown runs Terraform and the
// readers outside the clouds, and writes the resumed run directory below
// the owner's name; deletes through each Reaper, each PrincipalSweeper and
// the store; runs each VCSSweep; and writes reap.json and result.json,
// redacted of every value that names an account and every VCS sweep's
// secret, in its new or empty directory. NewCommand prints one line per
// owner, per principal sweep and per VCS sweep and fails with ErrRemaining
// when the report did not pass.
//
// # Dependencies
//
// cobra for the command, whose settings infraweave-lab loads;
// internal/devtools/lab's managedcloudplatform for the teardown, its
// provider interfaces and its runstate store, journal for the journal and
// result.json, evidence for private files and redaction, command for gh
// and git, and testinfrastructure for the run the teardown takes;
// test/lab's capabilityprofile for the hosting environment's roots. Its
// githubsources subpackage is the one sweeper, over GitHub's REST API.
package reap
