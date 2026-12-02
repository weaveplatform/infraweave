// Package suites holds the lab's suite files and the acceptance partitions,
// one YAML document per file, and embeds them so that infraweave-lab and the
// acceptance harness read the same definitions wherever they run. Package
// test/lab/suite decodes and validates them; nothing else reads Files.
//
// partitions.yaml places every scenario in a partition. Each other file,
// <suite>.yaml, is one suite: its target, the partition and tag expression
// it runs, its features, and for a cloud suite its clouds, platform cloud,
// bounds and optional providers.
//
// # Input and output
//
// Files is the embedded *.yaml of this directory. The package reads and
// writes nothing at run time.
//
// # Dependencies
//
// The standard library's embed alone.
package suites
