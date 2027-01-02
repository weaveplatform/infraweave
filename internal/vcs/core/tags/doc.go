// Package tags keeps the tags of the repositories stacks and modules read
// through a VCS integration, so that a page of stacks or modules answers them
// from one query and no provider call. A repository's first use queues a
// listing, so a provider that fails delays the tags and never the write that
// used the repository; the queue retries it. Tag pushes and tag deletions then
// change the stored list in the transaction that completes their delivery.
// Sweep lists the repositories in use that have no list yet, lists every other
// one again once a day, since a provider can drop a delivery and GitHub sends
// none for a push of more than three tags, and removes the lists of
// repositories no longer in use.
//
// The list holds the Bound newest tags. A raw Git repository has none: no
// webhook would keep its list true.
//
// # Input and output
//
// Inputs are repository uses, normalized tag events and the providers' tag
// listings. Outputs are the domain's vcs_repository_tags rows, listing and
// sweep jobs, and the tags of stacks and modules through their domains' api
// ports. It opens an integration's credential only to list.
//
// # Dependencies
//
// It imports the stacks and registry api packages, internal/kernel,
// platform/queue, platform/tx, and the domain's port and integration
// packages. The domain's root constructs it over the postgres adapter.
//
// ref: https://docs.github.com/en/webhooks/webhook-events-and-payloads#push
package tags
