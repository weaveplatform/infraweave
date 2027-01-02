// Package registry constructs the registry domain, an account's modules,
// after cloud and before vcs. API is its partial of the API's strict
// server, aliased RegistryAPI; Stream is its migration stream, which
// internal/app registers after state's; Held and Keys are its columns
// that hold other domains' rows and the key that finds a module, which
// internal/app pairs for the orphan count; SealedColumns are its columns for
// the key rotation; SpaceOf is the lookup of a module's space, which
// internal/app registers with the access domain for Entity;
// ContextAttachments and PolicyAttachments keep a module's attached
// contexts and policies, and GuardModules binds the domains asked before a
// module moves. BindEventIntegrations binds the events domain, which a
// module's view reads its webhooks and chat channels from and its delete deletes them through. RunModules, ModuleVersionsUsed and StackGuard are the back
// edges the runs and stacks domains record, read and delete stacks' use of
// module versions through.
//
// # Input and output
//
// None.
//
// # Dependencies
//
// It imports the domain's module service and its http and postgres adapters,
// the access, configuration, policies, runs and stacks api packages and platform/crypt and sql/migrate. Only
// internal/app and cmd/ import it, as the constructors rule enforces.
package registry
