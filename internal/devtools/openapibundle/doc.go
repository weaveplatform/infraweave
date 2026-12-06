// Package openapibundle writes the bundle of every service under
// api/src/<service>/ to api/<service>.openapi.yaml, the one document
// oapi-codegen, the server and the parity check read. BundleAll bundles
// each service directory under a root with test/openapibundle's Bundle,
// which holds the fragment rules, and writes the results.
//
// # Input and output
//
// BundleAll reads every service directory under its source root and writes
// <outDir>/<service>.openapi.yaml for each (make bundle: api/src to api/).
// It returns the services written, sorted, and stops at the first service
// that fails, naming it. Nothing touches the network.
//
// # Dependencies
//
// test/openapibundle for the bundle itself; tools/openapi-bundle runs it.
package openapibundle
