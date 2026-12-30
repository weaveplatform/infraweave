// Package chatlive is how the gherkin feature scenarios of a run on
// hosted-chat-services read the live chat service: the messages in the run's
// channel, the workspace the run posts to and what infraweave answered to a
// command or button. Everything is read through the run's relay, which alone
// holds the service's token. The package also holds the manifest of the Slack
// app the runs post with: infraweave's own, and leave to read the channel's
// messages back.
//
// # Input and output
//
// New takes the relay's origin on loopback, which the deployment manifest's
// chat section names. Workspace, Messages and Answers each ask it once and
// return what it answers, or its refusal, which carries the service's own
// error code. AnswerURL is an address whose requests the relay keeps.
// SlackAppManifest is embedded. Nothing is written.
//
// # Dependencies
//
// The standard library.
package chatlive
