// Package apihealth converts an integration's health to the API's shape, for
// every domain that serves integrations.
//
// # Input and output
//
// None: View converts a value in memory.
//
// # Dependencies
//
// It imports platform/outbound/health and platform/gen/api. The HTTP adapters
// of the vcs, cloud and events domains import it.
package apihealth
