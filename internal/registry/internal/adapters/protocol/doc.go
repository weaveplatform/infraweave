// Package protocol serves Terraform's module registry protocol under
// /registry/modules/v1/: the versions of a module and the download of one
// of them, answered as Terraform and OpenTofu expect and never as problem
// documents. A module is addressed as <account>/<name>/<provider>, the
// slug of the account and the module's name and Terraform provider. A
// caller who may not read the module, a caller with no credential and an
// unknown module are answered alike: an empty versions list, and a
// download that is not found.
//
// ref: decision 0014 § "Module protocol"
//
// # Input and output
//
// Routes mounts the handlers on the API listener's router. Each reads the
// principal the registry's authenticator put on the request's context,
// none for an anonymous caller, reads the module and its versions through
// Store and answers JSON.
//
// # Dependencies
//
// It builds on chi for routing, the access domain's api for the caller's
// account and its authorization, the version package for a version's
// number and metadata, and port for the module the store reads.
package protocol
