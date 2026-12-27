// Package api is the registry domain's port to the domains above it:
// Modules reads an account's modules by ID or by slug.
// RepositoryTagReader is what the module view reads a page of modules'
// repository tags through, which the vcs domain implements.
//
// # Input and output
//
// It declares interfaces and types only; the registry's assembly
// implements them over its store.
//
// # Dependencies
//
// It depends on kernel for the IDs it names.
package api
