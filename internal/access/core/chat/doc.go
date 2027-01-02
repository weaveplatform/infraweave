// Package chat decides what a request from Slack or Microsoft Teams may do,
// and manages the grants that let the people of a channel do something.
//
// # Input and output
//
// Service lists, reads, creates, updates and deletes the account's grants,
// each of which names one channel; the bindings of a grant's actor say what
// it allows and are written with it. Authorize takes a verified request and
// answers what it may do: under user management, what the channel's grant
// allows, which is for members of the connected workspace or team only,
// together with what the managed user with the person's chat ID may do, and
// under login policies, what the policies answer for the request. It reads
// each of these for that request, and whatever is missing, ambiguous or
// failing allows nothing.
//
// # Dependencies
//
// It imports the access API, the binding and authz cores and internal/kernel.
// The domain's root binds the store, the snapshots and the login policies.
//
// ref: decision 0007 § "Schemes and login"
package chat
