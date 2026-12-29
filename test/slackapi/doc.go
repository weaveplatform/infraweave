// Package slackapi is a fake of the parts of Slack infraweave calls and is
// called by: the web API's OAuth exchange, messages, channels and users, the
// answers to commands and buttons, and signed requests of a workspace.
//
// # Input and output
//
// New starts the fake on a loopback port and Close stops it. The fields of
// an App are what its calls must present. Fail scripts an answer of one
// method, Messages and Answers are what was sent, and Signed is a request as
// Slack signs it. The fake keeps every message by channel and timestamp, so
// that an edit of one that is not there fails as in Slack.
//
// # Dependencies
//
// chi and the standard library.
package slackapi
