// Package vcslive is how the vcs suite's scenarios reach the live VCS
// provider of a run on hosted-vcs-providers: the webhook ingress the provider
// delivers to, the repository hooks Terraform sets on the providers
// without an App, Git pushes to the run's repositories and the native
// feedback the providers show. It is not part of infraweave's provider
// adapters or application wiring.
//
// # Input and output
//
// The scenarios use the run's existing credentials, which the vcs
// platform hands them in the environment, to set short-lived hooks and to
// read native feedback. A request a provider refuses fails with its status,
// message and error codes. The hook variables and diagnostics Terraform
// reads and writes are readable by their owner alone. TerraformHooks
// applies the provider's root against the stage the platform applied:
// its data directory and variables file, which the deployment manifest's
// vcs section names; an apply Bitbucket Cloud refuses with
// UnresolvedDestination, as it does a hook URL its resolver cannot resolve
// yet, or a provider answers with HTML is applied again for up to ResolutionBound, and any other failure
// fails at once, and the resources each apply created are kept with their
// IDs. The ingress records each delivery it receives, and
// WriteFailureEvidence writes those records, the listener's connection counts
// (accepted, and closed before a request byte, which tells a connection
// the provider dropped from one it never made) and, on GitLab, the repository
// hooks' recent events, Sidekiq's queue metrics or why GitLab refused them
// and, for each delivery GitLab
// recorded without an HTTP status, its own error message and the log lines that
// name a web hook (exceptions_json.log, application_json.log and Sidekiq's log),
// read from its container, each read under its own deadline so a slow one costs
// no other, and, on Bitbucket Cloud,
// the repository hooks' URL, state and events with the reason the REST API
// serves no request history (the hook keeps its history enabled for the
// repository's webhooks page), on Azure DevOps, each service hook subscription
// that delivers to the scenario's listener or that the hooks root created
// (Terraform address, event type, status, repository and project filters, the
// newest notification's result, and whether Azure DevOps answers 404 for a
// created one's ID) with the notifications Azure DevOps recorded for it (times,
// status, result, the listener's response and Azure DevOps's error; never the
// request, its body or the basic-auth secret), each read under its own deadline
// and a failed read recorded in the file, and, from the database the
// scenario's servers use, queue-jobs.json: each platform queue job that has
// not succeeded, with its kind, state, attempt, run time, lease and last
// error, and the sessions waiting on a lock with those blocking them and their
// locks, or why the read failed, under its own deadline. WriteNativeComment
// keeps a posted comment's marker and the creation time the provider stamped
// on it. PushBranch pushes files in one commit to a branch, an orphan one or
// one it clones, BranchHead reads a branch's advertised head and
// DeleteBranch deletes one, each with the credential as the HTTP
// Authorization header alone, never in a URL; GitOrigin points a GitHub
// repository's Git operations at a stand-in. All of it goes beside a failed scenario's evidence, with the run's
// secrets replaced.
//
// # Dependencies
//
// The standard library, the Docker CLI (docker exec, to read GitLab's
// container), the caller's database reader (psql in the scenario's
// PostgreSQL container), go-git, chi, the platform's
// private-file helper and internal/platform/testkit/repofiles, through which it reads CA files
// and a clone's main.tf under the caller's test. Calls have caller-owned
// deadlines. Cleanup uses an independent bounded context, and a failed
// restore remains a failure rather than a skipped run.
package vcslive
