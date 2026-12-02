package suites

import "embed"

// Files holds partitions.yaml and every suite file.
//
//go:embed *.yaml
var Files embed.FS
