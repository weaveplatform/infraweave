// Package slack is Slack as the hosted-chat-services infrastructure runs
// against it: the settings a run needs and what Slack says of them, the
// relay between the run and Slack, and the deletion of the run's messages.
//
// Check asks Slack who the bot token is of, whether it carries every
// permission of the test's app manifest, whether the member is a person of
// that workspace and whether the app is in the channel; what is wrong names
// its setting and carries Slack's own code. Relay exchanges an account's code
// for a token made for the run, forwards the four methods infraweave calls
// with the app's own token in its place, refuses every other method, and
// keeps the answers infraweave sends to commands and buttons. Clean deletes
// the app's own messages, a thread's replies before its first message, and
// reads the channel again.
//
// # Input and output
//
// Slack's web API over HTTPS. A call that Slack limits is made again after the
// seconds its Retry-After asks for. The variables LAB_SLACK_BOT_TOKEN,
// LAB_SLACK_CHANNEL_ID and LAB_SLACK_MEMBER_ID are read through the Host. The
// token goes to Slack alone, in the Authorization header; nothing is written.
//
// # Dependencies
//
// hostedchatservices for the Service it implements, evidence for the values a
// run keeps to itself, test/lab/chatlive for the relay's paths and the test's
// app manifest, and chi.
package slack
