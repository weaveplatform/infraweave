// Package modulemetadata describes a module's source as the registry
// answers a version's metadata: its root module, each directory directly
// under modules and each under examples, with their inputs, outputs,
// resources, provider dependencies, README and CHANGELOG. The server
// describes a version from its archive, and the runner describes it in a
// PARSE run, in the module's runner image, so both yield one document.
// A file that does not parse leaves what it declares out and is no
// error.
//
// ref: decision 0014 § "Module versions"
// ref: report 15 § 6.6
//
// # Input and output
//
// Describe takes an fs.FS of the source at the module's project root and
// the module's name, and answers a Metadata, which marshals to the
// version's metadata document; an error only when fsys cannot be read.
//
// # Dependencies
//
// HashiCorp's terraform-config-inspect and hcl, and the standard
// library, so the agent and the server both link it.
package modulemetadata
