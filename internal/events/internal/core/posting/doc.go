// Package posting is the sink that writes to the channels of a chat system.
// A run has one message in a channel, which is edited as the run goes on.
// Anything else is a message of its own, or a reply in the thread its rule
// names.
//
// # Input and output
//
// New takes a chat system, the store of what was posted to it, and readers
// of runs, stacks and modules. Deliver sends one delivery, whose target ends
// in a channel, and Follow answers the channels that show a run or are
// subscribed to its stack. Show makes a run's message show its planned changes or hide them. A refusal that may pass is retried, after as long
// as the chat system asked; any other fails the delivery with the system's
// own code and words.
//
// Each message has a row that one delivery holds while the chat system is
// called. The row exists before the run is read, so whichever change of the
// run comes later finds it and edits the message again. A message therefore
// ends in the run's last state, whatever order the deliveries come in and
// whichever server sends them. A server that dies between posting and
// recording posts again.
//
// # Dependencies
//
//   - internal/events/internal/core/port: the delivery contract
//   - internal/events/internal/core/rendering: the words of what is no run
//   - internal/events/internal/core/runmessage: the message of a run
//   - internal/platform/queue: retries, waits and lasting failures
//   - internal/runs/api, internal/stacks/api, internal/registry/api: runs and
//     the stacks and modules they belong to
//   - internal/policies/api: the policies' rules
//
// ref: decision 0015 § "Slack, Teams and pull requests"
package posting
