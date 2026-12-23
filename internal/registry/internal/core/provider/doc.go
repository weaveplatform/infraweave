// Package provider is the registry's Terraform provider service: a
// provider's type, which is its ID, its space, description and labels,
// and its lifecycle; and its versions: a draft's checksum files and
// platforms, uploaded to object storage at signed URLs bound to their
// declared size and SHA-256, its description and its lifecycle. Every
// write runs in one transaction that holds the space the provider names,
// or the version's provider.
//
// # Input and output
//
// Service takes a principal and a provider's create, type or change and
// answers the provider as the store keeps it, or a *Missing, a
// *kernel.Invalid or the store's refusals. Versions takes a principal and
// a version's create, platform, description or delete and answers the
// version with the signed URLs of its uploads, or a *Missing, a *Denied,
// a *kernel.Invalid, ErrInvalidState or the store's refusals.
//
// # Dependencies
//
// It imports the registry's port and gpg packages, the access api
// package, which names and holds spaces and decides actions,
// internal/kernel, platform/objectstore and platform/tx.
package provider
