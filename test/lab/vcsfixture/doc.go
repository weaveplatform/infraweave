// Package vcsfixture owns the scheduled VCS lab's verification resources: the
// webhook ingress, the repository hooks Terraform sets on the providers
// without an App, Git access to the lab's repositories and the native
// feedback the providers show. It is not part of infraweave's provider
// adapters or application wiring.
//
// # Input and output
//
// The lab uses its existing dedicated credentials to provision short-lived
// hooks and to inspect native feedback. The hook variables and diagnostics
// Terraform reads and writes are readable by their owner alone.
//
// # Dependencies
//
// The package uses the standard library, pinned Git/GitHub clients, chi,
// the platform's private-file helper, and test/repofiles, through which it
// reads CA files and a clone's main.tf under the caller's test. Calls have
// caller-owned deadlines. Cleanup uses an independent bounded context, and
// a failed restore remains a failure rather than a skipped lab.
package vcsfixture
