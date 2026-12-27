// Package http is the events domain's HTTP adapter: Server, the domain's
// partial of the API's strict server, which serves the notification inbox
// of the caller's account.
//
// # Input and output
//
// Search, Suggest and Count read the inbox. Dismiss, DismissGroup and
// DismissAll close entries; an ID or group that names no open entry is no
// error. The listener's controls have decided that the caller administers
// the account.
//
// # Dependencies
//
// It imports the inbox core, internal/kernel, the generated API and
// platform/httpkit's apisearch and problem. The events domain's assembly
// constructs it.
//
// ref: decision 0015 § "Inbox"
package http
