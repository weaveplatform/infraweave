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
// read native feedback. The hook variables and diagnostics Terraform
// reads and writes are readable by their owner alone. TerraformHooks
// applies the provider's root against the stage the platform applied:
// its data directory and variables file, which the deployment manifest's
// vcs section names. The ingress records each delivery it receives, and
// WriteFailureEvidence writes those records and, on GitLab, the repository
// hooks' recent events and Sidekiq's queue metrics, and, on Bitbucket Cloud,
// the repository hooks' URL, state and events with the reason the REST API
// serves no request history (the hook keeps its history enabled for the
// repository's webhooks page), beside a failed scenario's evidence, with the
// run's secrets replaced.
//
// # Dependencies
//
// The standard library, go-git, chi, the platform's
// private-file helper and test/repofiles, through which it reads CA files
// and a clone's main.tf under the caller's test. Calls have caller-owned
// deadlines. Cleanup uses an independent bounded context, and a failed
// restore remains a failure rather than a skipped run.
package vcslive
