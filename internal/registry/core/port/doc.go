// Package port declares the registry's store contract: the Module row and
// the Store the module service reads and writes it through.
//
// # Input and output
//
// Module carries a module's identity, its space, its source and its
// settings, with the version its ETag is derived from. Store's methods
// join the transaction the context carries; ErrNotFound and *SlugTaken
// are its refusals.
//
// # Dependencies
//
// It imports only the standard library and internal/kernel. The module
// service consumes these interfaces and the postgres adapter implements them.
package port
