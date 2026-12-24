// Package apiusage reads from the product's source which operations of the
// API have a handler and which response fields its code gives a value.
//
// Read type-checks internal/app and every package of the module it reaches.
// An operation is handled when apiServer, the strict server internal/app
// composes, answers it with a method of its own rather than the stub of
// UnimplementedStrict. A response field is unset when it can appear in the
// 2xx answer of a handled operation, product code builds the type that holds
// it, and no code assigns it or every assignment gives the same literal
// value; Unset.Value says which. A field of a type no code builds is not
// reported, since the field that would hold that type is.
//
// Packages outside the module are not loaded, so an expression whose type
// only they define has none. An assignment to a field of such an expression
// counts for every field of that name: a field is reported only when no code
// can be setting it.
//
// # Input and output
//
// It reads the Go source under internal/ through the file system it is
// given, as GOOS=linux builds it, and writes nothing. It runs no go command,
// so it needs neither a build cache nor the module's dependencies.
//
// # Dependencies
//
// go/build, go/parser and go/types of the standard library.
// internal/devtools/specref reports what it finds.
package apiusage
