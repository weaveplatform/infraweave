// Package assembly constructs the registry domain, an account's modules,
// after cloud and before vcs. API is its partial of the API's strict
// server, aliased RegistryAPI; Stream is its migration stream, which
// internal/app registers after state's; Held and Keys are its columns
// that hold other domains' rows and the key that finds a module, which
// internal/app pairs for the orphan count; SealedColumns are its columns for
// the key rotation; SpaceOf is the lookup of a module's space, which
// internal/app registers with the access domain for Entity;
// ContextAttachments and PolicyAttachments keep a module's attached
// contexts and policies, and GuardModules binds the domains asked before a
// module moves.
//
// # Input and output
//
// None.
//
// # Dependencies
//
// It imports the domain's module service and its http and pg adapters,
// the access, configuration and policies api packages and platform/crypt and sql/migrate. Only
// internal/app and cmd/ import it, as the constructors rule enforces.
package assembly
