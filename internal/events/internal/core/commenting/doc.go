// Package commenting sends notifications as comments on pull requests.
//
// # Input and output
//
// Service is the sink of pull request deliveries, each of which names one
// pull request that the router found in the repository of the event's stack
// or module. Deliver hands the rule's text to the VCS domain, which posts it
// in a job of its own and reports what the provider refuses. A deduplication
// key names one comment for each pull request, which later text replaces;
// without one each delivery is another comment. A text that is too long is
// cut when the rule allows it and fails the delivery otherwise, and a pull
// request that is closed since is skipped.
//
// # Dependencies
//
// It imports the domain's port contracts and router, the policies, registry,
// runs and vcs APIs, internal/kernel and platform/internalerror and queue.
// Assembly binds the comments and the transaction.
//
// ref: decision 0015 § "Slack, Teams and pull requests"
package commenting
