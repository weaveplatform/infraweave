// Package connecting connects an account to a Slack workspace, with the
// account's own Slack app or the installation's.
//
// # Input and output
//
// SetApp, DeleteApp and Config manage the account's own app, and Manifest is
// what Slack makes one from. Redirect answers the address in Slack where a
// workspace's admin accepts the app, and Connect finishes that with what
// Slack sends the browser back with: the caller must be the one that
// started, once, within ten minutes. A workspace belongs to one account per
// app. Inbound finds the app that a request from Slack is addressed to, and
// Removed forgets a workspace whose admins removed it. No secret or token
// is in an audit entry or an error. Own and Entry are what an account's own app
// has in common in every chat system: an ID that comes before its credentials,
// and connections that end with it.
//
// # Dependencies
//
// It imports the webhooks core, whose audit actor and FIPS rule it shares,
// internal/kernel and platform/crypt. The domain's root binds the store and Slack.
//
// ref: decision 0015 § "Slack, Teams and pull requests"
package connecting
