package hostingenvironments

import "embed"

// Files holds gherkin-placement.yaml and every capability profile file. A *
// in an embed pattern does not cross a slash, so each level has its own
// pattern.
//
//go:embed *.yaml */*.yaml
var Files embed.FS
