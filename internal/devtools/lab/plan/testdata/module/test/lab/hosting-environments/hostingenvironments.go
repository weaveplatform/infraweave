package hostingenvironments

import "embed"

// Files holds the capability profile files.
//
//go:embed *.yaml */*.yaml
var Files embed.FS
