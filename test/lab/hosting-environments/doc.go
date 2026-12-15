// Package hostingenvironments holds the capability profile catalogue, one
// YAML document per file, and embeds it so that infraweave-lab and the
// acceptance harness read the same definitions wherever they run. Package
// test/lab/capabilityprofile decodes and validates the files; nothing else
// reads Files.
//
// Each directory is a platform hosting environment: local-machine, aws,
// azure or gcp. Each <hosting-environment>/<capability-profile>.yaml is one
// platform capability profile: what it runs, its target, its gherkin
// placement and tag expression, its feature path, the provisioned test
// infrastructure it stands up and the Terraform roots it applies. Each
// cloud hosting environment's environment.yaml describes its managed cloud
// platform: the Terraform roots in the order a run applies them, the
// worker pool clouds, the bounds a reviewer approves, the capability
// profiles that run on its one deployment and the prerequisites outside
// the clouds a run needs; its managed cloud platform profiles name none of
// those themselves.
// gherkin-placement.yaml, at the root, places every gherkin feature scenario
// in a capability profile's tag group or a parallel job partition.
//
// # Input and output
//
// Files is the embedded *.yaml of this directory and its hosting
// environments' directories. The package reads and writes nothing at run
// time.
//
// # Dependencies
//
// The standard library's embed alone.
package hostingenvironments
