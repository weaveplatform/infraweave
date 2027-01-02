// Package sharing is the registry's module sharing: the set of spaces of
// a module's account and accounts of its organization a module is shared
// to, and the one rule that decides whether a caller reads a module,
// through its own space, a share or its publication.
//
// # Input and output
//
// Service takes a principal and a module's ID with the spaces and the
// accounts to share it with, and answers the module and its shares as the
// store keeps them, or a *module.Denied, a *module.Missing or a
// *kernel.Invalid naming the entry it refuses. Reads takes a principal,
// the zero one for a caller with no credential, and a module, and answers
// whether the caller reads it.
//
// # Dependencies
//
// It imports the registry's port, the module service's refusals, the
// access and features api packages, internal/kernel and platform/tx. The
// access domain's spaces are held while a share names them, its
// authorizer decides each target, and its accounts resolve an account's
// subdomain in the module's organization.
package sharing
