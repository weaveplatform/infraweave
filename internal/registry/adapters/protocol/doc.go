// Package protocol serves Terraform's module and provider registry
// protocols, answered as Terraform and OpenTofu expect and never as
// problem documents. Under /registry/modules/v1/ it serves the versions of
// a module and the download of one of them, and under
// /registry/providers/v1/ the published versions of a provider and the
// package one of them has for a platform.
//
// A module is addressed as <account>/<name>/<provider>, the
// slug of the account and the module's name and Terraform provider. A
// caller who may not read the module, a caller with no credential and an
// unknown module are answered alike: an empty versions list, and a
// download that is not found. A provider is addressed as <account>/<type>.
// Its protocol tells the two apart: a caller with no credential is
// unauthorized, whether or not the provider exists, and one who may not
// read it is answered not found.
//
// In proxy mode a download answers URLs of the server's own, which the
// file route under /registry/files/ streams the file from, to a client
// that presents the token in the URL alone.
//
// ref: decision 0014 § "Module protocol", § "Provider protocol"
//
// # Input and output
//
// Routes mounts the handlers on the API listener's router. Each reads the
// principal the registry's authenticator put on the request's context,
// none for an anonymous caller, reads the module and its versions through
// Store, or the provider and its versions through Providers, and answers
// JSON. The file route reads no principal: it opens the token and streams
// the object through Files. FileURL answers the URL either mode serves an
// object at, which the served API's artifact URL is too.
//
// # Dependencies
//
// It builds on chi for routing, the access domain's api for the caller's
// account and its authorization, the version package for a version's
// number and metadata, the provider package for a provider's published
// versions, port for the module and provider the store reads, and
// filetoken for the file URLs' tokens.
package protocol
