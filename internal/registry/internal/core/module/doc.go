// Package module is the registry's module service: a module's identity,
// derived from its repository's name or from the name and provider given,
// and the module's lifecycle in its space. Every write runs in one
// transaction that holds the space the module names.
//
// # Input and output
//
// Identify takes a repository name, a module name and a provider and
// answers the module's Identity, or a *kernel.Invalid at /name that
// carries the refusal's words. Service takes a principal and a module's
// create or ID and answers the module as the store keeps it, or a
// *Denied, a *Missing or a *kernel.Invalid.
//
// # Dependencies
//
// It imports the registry's port, the access, configuration and policies
// api packages, internal/kernel and platform/tx. ContextAttachments and
// PolicyAttachments keep the contexts and policies attached to a module
// for the configuration and policies domains; each module write tells
// their Changes, and a move of a module asks their Guards. BindEventIntegrations
// binds the domain that keeps a module's webhooks and subscriptions, which a delete tells.
package module
