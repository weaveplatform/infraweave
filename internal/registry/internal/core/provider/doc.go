// Package provider is the registry's Terraform provider service: a
// provider's type, which is its ID, its space, description and labels,
// and its lifecycle; and its versions: a draft's checksum files and
// platforms, uploaded to object storage at signed URLs bound to their
// declared size and SHA-256, its description, its publishing, which
// commits and checks every file, its revoking, its verification of the
// GPG signature over its SHA256SUMS file and the checksums it lists, and
// its documentation, read from one archive, typed by each file's path and
// replaced whole.
// Every write runs in one transaction that holds the space the provider
// names, or the version's provider.
//
// # Input and output
//
// Service takes a principal and a provider's create, type or change and
// answers the provider as the store keeps it, or a *Missing, a
// *kernel.Invalid or the store's refusals. Versions takes a principal and
// a version's create, platform, description, documentation, publish,
// revoke, verify or delete and answers the version, with the signed URLs
// of its uploads where it declares them, or a *Missing, a *Denied, a
// *DocsTooLarge, a *kernel.Invalid, ErrInvalidState or the store's
// refusals, and one documentation file's content by its key. It also
// answers the registry protocol the PUBLISHED versions of a provider and
// the package one has for a platform, port.ErrNotFound for any other, and
// the object key of one of a version's artifacts. Verify takes a key's armour,
// a SHA256SUMS file, its signature and the registered archives and
// answers nil, ErrSignature, ErrArchiveNotListed or ErrArchiveChecksum.
//
// # Dependencies
//
// It imports the registry's port and gpg packages, the access api
// package, which names and holds spaces and decides actions,
// internal/kernel, platform/objectstore and its blobs package, whose
// refusals a publish names, platform/tx, golang.org/x/sync/errgroup,
// which bounds the documentation files written at once, and
// github.com/ProtonMail/go-crypto/openpgp, which reads the key and
// checks the signature.
package provider
