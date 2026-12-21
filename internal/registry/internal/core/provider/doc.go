// Package provider is the registry's Terraform provider service: a
// provider's type, which is its ID, its space, description and labels,
// and its lifecycle. Every write runs in one transaction that holds the
// space the provider names.
//
// # Input and output
//
// Service takes a principal and a provider's create, type or change and
// answers the provider as the store keeps it, or a *Missing, a
// *kernel.Invalid or the store's refusals.
//
// # Dependencies
//
// It imports the registry's port, the access api package, which names
// and holds spaces, internal/kernel and platform/tx.
package provider
