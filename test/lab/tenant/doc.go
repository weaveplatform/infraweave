// Package tenant is the SQL that gives an empty installation its first
// account: the organization, the account with its spaces and system roles,
// and an API key that administers it. No API call can create them, because
// each needs a caller that already has an account.
//
// # Input and output
//
// Seed.SQL answers the statements for the UUIDs, names and secret digest it
// is given. The caller runs them. Repeating them changes nothing, so every
// replica of a server may seed the same tenant.
//
// # Dependencies
//
// The standard library. The acceptance harness and infraweave-lab's chat
// command seed their tenants with it.
package tenant
