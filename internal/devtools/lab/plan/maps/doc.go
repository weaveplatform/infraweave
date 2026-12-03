// Package maps reads the selection maps the merge queue records:
// reads.json, what each package's tests read from the repository, and
// features.json, what each acceptance feature covered and which step
// packages it used. Both are strict JSON of Schema 1 with the commit they
// were recorded at:
//
//	{"schema": 1, "commit": "<40 hex>",
//	 "reads": {"<package dir>": {"files": ["<path>"], "dirs": ["<dir>"]}}}
//	{"schema": 1, "commit": "<40 hex>",
//	 "features": {"features/<area>/<topic>.feature":
//	   {"packages": ["<import path>"], "steps": ["<import path>"]}}}
//
// Paths are relative to the repository, features to test/acceptance. The
// directory "." is the root's listing: the names directly at the root. A map
// of another schema, with an unknown key, that does not decode, or whose
// commit differs from the other's is refused with ErrMaps.
//
// # Input and output
//
// Load reads the two files from a directory, and ParseFeatures decodes
// features.json alone, as a recorded run writes it. Fetch lists and downloads
// the selection-maps-<commit> GitHub Actions artifact through gh, trying
// each given commit newest first. Nothing is written.
//
// # Dependencies
//
// The standard library, and gh on PATH for Command.
package maps
