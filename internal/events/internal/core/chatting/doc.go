// Package chatting does what a person asks for in a chat channel: subscribe
// the channel to a stack, trigger a run, and confirm, discard or look into
// one.
//
// # Input and output
//
// New takes one chat system and the store of its requests. Receive takes a
// request the chat system is known to have sent, keeps it once however often
// it is sent, and answers at once; a job that Act handles does the rest. Act
// asks the access domain what the person and the channel may do, does it, and
// answers the person or the channel. The change, its audit entry and the
// answer are committed together, so a job that runs again only answers
// again.
//
// Nothing a request names is trusted: the account is the one the workspace is
// connected to, and a stack or run is looked up in it. A request that is too
// old to be answered is not acted on.
//
// # Dependencies
//
//   - internal/events/internal/core/port: the chat system's refusals and skips
//   - internal/events/internal/core/posting: channels and their messages
//   - internal/events/internal/core/webhooks: the owner of a subscription
//   - internal/platform/queue: the job
//   - internal/access/api: what a request may do
//   - internal/runs/api, internal/stacks/api, internal/registry/api: runs and
//     the stacks and modules they belong to
//
// ref: decision 0015 § "Slack, Teams and pull requests"
package chatting
