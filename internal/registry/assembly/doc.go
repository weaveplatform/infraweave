// Package assembly constructs the registry domain, an account's modules,
// after cloud and before vcs. API is its partial of the API's strict
// server, aliased RegistryAPI; Stream is its migration stream, which
// internal/app registers after state's; SealedColumns are its columns for
// the key rotation; SpaceOf is the lookup of a module's space, which
// internal/app registers with the access domain for Entity.
//
// # Input and output
//
// None.
//
// # Dependencies
//
// It imports the domain's module service and its http and pg adapters,
// the access api package and platform/crypt and sql/migrate. Only
// internal/app and cmd/ import it, as the constructors rule enforces.
package assembly
