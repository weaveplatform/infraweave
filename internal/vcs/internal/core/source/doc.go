// Package source resolves the commits of a stack's repository: Service
// implements vcsapi.Sources by reading the stack's settings and asking the
// Source of the provider they name. A provider without a Source is
// refused as a *kernel.Invalid naming /provider, a repository URL the
// Source refuses as one naming /repositoryURL, and a ref the repository
// lacks as vcsapi.ErrRefNotFound. A provider that fails or drops the call
// is asked again, three times in all; the error of one that keeps failing
// is kernel.ErrUnavailable and carries the *kernel.ProviderFailure that
// says what it answered. Resolver is the same resolution as the stacks
// domain's stacksapi.StackSources, a ref the repository lacks being
// stacksapi.ErrRefNotFound. Track sets a stack's branch head and tracked
// commit to its branch's head, set by infraweave; a stack gone or without
// a source it can read is skipped, and a repository or branch its host
// lacks fails the job for good, as a retry finds it no more. Track, and the
// check of a module's source, also start the list of the repository's tags
// where it has none, which calls no provider. The Source
// reaches the repository through the integration the stack uses, its own
// or its provider's default, which Integrations finds; a stack whose
// integration was deleted is refused as a *kernel.Invalid.
//
// Runs is the Service as the runs domain's runsapi.RunSources: a run's
// source as an archive the server builds once per run, by fetching the
// commit with the integration's credential, which its provider's
// port.GitCredentials gives and which never leaves the domain, packing
// it through the Archiver with the sparse paths and a depth-1 .git that
// names no remote, and keeping it in the sources store under the account
// and the run; Release deletes it in the transaction that ends the run.
// File reads a bounded file at the run's immutable commit; a missing file
// is distinct from a provider failure or an oversized file. Modules and
// ModuleRuns read a module's repository the same way.
//
// ref: decision 0012 § "Source access for runs"
//
// # Input and output
//
// New takes Deps: the database, the stacks domain's api, each provider's
// Source by its served VCSProvider value, the domain's Integrations, the
// Fetcher and Archiver of Git fetches, the Objects of the sources store
// and the clock.
//
// # Dependencies
//
// It imports the standard library, internal/kernel, platform/objectstore,
// platform/queue, platform/tx, the registry, runs and stacks api packages
// and the domain's api and port packages. The domain's assembly
// constructs it.
package source
