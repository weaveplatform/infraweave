// Package registryhttp is the registry's partial of the API's strict server: the
// operations of the Modules tag that the registry serves, over the module
// service. Every operation it does not serve answers 501 through the
// API's UnimplementedStrict.
//
// # Input and output
//
// Each handler takes its generated request object and answers its
// generated response, a module as the Module schema shows it with its
// ETag and the contexts, environment and policies attached to it, or a problem: *module.Denied as forbidden, *module.Missing as
// not-found, and a *kernel.Invalid or a stale If-Match as the API's
// problem register answers them. StackVersions renders the versions stacks
// use as the Version schema shows them, for the stack view.
//
// # Dependencies
//
// It imports the generated API, the registry's module service and port,
// the access, configuration, policies and stacks api packages, internal/kernel and platform/httpkit/problem
// and strict.
package registryhttp
