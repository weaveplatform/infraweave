// Package openapibundle merges the spec fragments under api/src/<service>/
// into the one document that oapi-codegen, the server and the parity check
// read. Authors edit fragments so families can be written in parallel
// without one enormous file; the bundle is generated and committed so a
// reader of api/<service>.openapi.yaml sees the whole surface.
//
// The rules match weaveplatform-artifact-registry's bundler, so fragments
// read the same in both repositories: info.yaml holds the document head,
// every other *.yaml holds only paths and components, and nothing may be
// defined twice. Bundle merges one service directory, and the result must
// validate as OpenAPI 3.0.3.
//
// # Input and output
//
// Bundle reads the *.yaml files of one directory and returns the bundle;
// it writes nothing and touches no network.
//
// # Dependencies
//
// It imports yaml.v3 for the fragments and kin-openapi for validation, and
// nothing of this module.
package openapibundle
