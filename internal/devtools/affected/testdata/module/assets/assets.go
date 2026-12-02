// Package assets embeds its files directory.
package assets

import "embed"

// Files are the embedded files.
//
//go:embed files
var Files embed.FS
