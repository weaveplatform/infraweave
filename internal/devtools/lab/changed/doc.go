// Package changed is infraweave-lab changed: whether a scheduled job has
// something to run, because something it covers changed since its last
// pass.
//
// Nothing reruns unchanged code on a schedule, so a scheduled job runs
// only when an input changed since the newest run in which it passed.
// LastPass finds that run among the workflow's newest completed runs on
// main: one in which every job of the job's name, or matrix leg of it,
// concluded success, so a run that skipped the job is no pass.
//
// A job that names a hosting environment and capability profile has its
// inputs derived from the catalogue by Inputs, rule by rule: the profile's
// files (its YAML, its environment.yaml and the gherkin placement), its
// Terraform roots and the local modules they source, the feature files it
// runs, go.mod and go.sum, what its test binaries, its provisioned test
// infrastructure's packages and the binaries it runs link, and the paths
// main recorded its test binaries reading. Decide diffs the pass's commit
// to HEAD and names each changed input with the rule that derived it. A
// scheduled run that the capability profile files declare, with
// postgresNext, stress or vendorsUpstream, takes its packages, paths and
// parallel job partitions from those files, and a change to one of them
// counts. Any other job lists its inputs by hand: path
// patterns, package patterns whose main-module dependencies and tests
// count, parallel job partitions a test selection from the pass selects, and an
// inputs file that differs from the one the pass uploaded as
// inputs-<job>.
//
// With a status context, the last pass is the newest of main's newest 300
// commits whose combined commit status has the context in state success,
// read by LastPassByStatus with one GraphQL query per 100 commits; a status
// belongs to a commit, so --inputs, which compares with a run's artifact, is
// refused beside it. No such commit counts as a change.
//
// Whatever it cannot establish counts as a change, so the job runs. Write
// prints the decision as one Markdown line, and the command appends
// <key>=<true|false> and last-pass=<commit> to --output, $GITHUB_OUTPUT in
// Actions.
//
// ref: decision 0016
//
// # Input and output
//
// It runs gh api against the repository's workflow runs, jobs, artifacts,
// commit statuses and recorded reads, git cat-file and git diff in the repository, go
// list, and the test selection from the pass's commit, all through the Tools it is
// given; reads the embedded catalogue, the checkout's feature files and
// Terraform roots, and the --inputs file; prints to standard output; and
// appends to the --output file. It changes nothing else.
//
// # Dependencies
//
// cobra for the command, whose settings infraweave-lab loads;
// internal/devtools/lab's sel, for the test selection's format, the feature files
// and the shipped binaries; its import graph and recorded reads; the
// capability profile catalogue; and hcl for the Terraform module sources.
package changed
