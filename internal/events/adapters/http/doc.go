// Package eventshttp is the events domain's HTTP adapter: Server, the domain's
// partial of the API's strict server, which serves the notification inbox
// of the caller's account and the webhooks of its spaces, stacks and modules.
//
// # Input and output
//
// Search, Suggest and Count read the inbox. Dismiss, DismissGroup and
// DismissAll close entries; an ID or group that names no open entry is no
// error. The listener's controls have decided that the caller administers
// the account.
//
// The webhook operations create, change, delete, read and search named
// webhooks, set and remove their secret headers, and read what was sent to
// one and answered; the owned ones do the same for the webhooks of a stack or
// module. The controls have decided on the webhook's space. No answer holds a secret or a secret
// header's value.
//
// The Slack operations manage the account's Slack app and its workspace, and
// SlackCallback is the page Slack sends an admin's browser back to. The Teams operations
// manage the account's Teams bot, its app package and the codes that connect
// teams, and read the connected ones.
//
// The stream operations follow a run's log, a run, a stack's runs or a pool's
// queue as server-sent events, for as long as the streaming core sends them.
//
// # Dependencies
//
// It imports the inbox, webhooks, calling, connecting, joining and streaming cores, the access and stacks APIs, internal/kernel,
// platform/crypt, the generated API and platform/httpkit's apisearch, moving,
// page, problem and strict. The events domain's root constructs it.
//
// ref: decision 0015 § "Inbox"
package eventshttp
