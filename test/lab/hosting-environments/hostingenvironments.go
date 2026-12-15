package hostingenvironments

import "embed"

// Files holds gherkin-placement.yaml, every capability profile file and
// each cloud hosting environment's environment.yaml. A * in an embed
// pattern does not cross a slash, so each level has its own pattern.
//
//go:embed *.yaml */*.yaml
var Files embed.FS
