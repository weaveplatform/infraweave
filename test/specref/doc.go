// Package specref generates the Spacelift Deploy reference, a
// resource-oriented REST OpenAPI 3 document, from the sources committed in
// its reference directory, and checks the committed document against them.
//
// ReadSources reads a reference directory: the GraphQL introspection
// (ParseIntrospection), rest-mapping.yaml (ParseMapping), the Bruno
// collection's inventory, the Terraform provider's schema and the root
// fields each of its resources calls, and sources.lock.yaml. Generate maps
// every GraphQL root field to a REST route by the GraphQL-to-REST mapping
// rules and rest-mapping.yaml (BuildPlan), renders the routes and the types
// they reach as a document (BuildOpenAPI) described from the Bruno docs and
// the Terraform attributes, validates it as OpenAPI 3.0.3, and reports in
// coverage.md how every root field and Terraform resource landed (Report).
// CheckDir fails with ErrDrift when the committed spacelift.openapi.yaml or
// coverage.md is not what the sources beside them generate, and CheckFiles
// compares any set of files with a directory's. FixtureSources and
// WriteFixture are a small reference that exercises every routing rule and
// schema mapping, for the tests of the generator and of the tools built on
// it.
//
// ref: decisions 0001, 0002 and 0016; report 02
//
// # Input and output
//
// ReadSources and CheckDir read the reference directory they are given,
// CheckFiles reads the files it compares, and WriteFixture writes the
// fixture's sources into the directory it is given. Generate and the rest
// work in memory. Nothing here touches the network or runs a program.
//
// # Dependencies
//
// It imports kin-openapi to build and validate the document and yaml.v3
// for the mapping, the lock and the committed YAML, and nothing of this
// module.
package specref
