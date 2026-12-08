// Package maps reads the selection maps each pull request's run records
// and main publishes: reads.json, what each package's tests read from the
// repository, and features.json, what each acceptance feature covered,
// which step packages it used, the commit whose run recorded it and the
// paths confirmed selection misses added to it. Both are strict JSON of
// Schema 2 with the commit they belong to:
//
//	{"schema": 2, "commit": "<40 hex>",
//	 "reads": {"<package dir>": {"files": ["<path>"], "dirs": ["<dir>"]}}}
//	{"schema": 2, "commit": "<40 hex>",
//	 "features": {"features/<area>/<topic>.feature":
//	   {"packages": ["<import path>"], "steps": ["<import path>"],
//	    "commit": "<40 hex>", "paths": ["<path>"]}}}
//
// Paths are relative to the repository, features to test/acceptance. The
// directory "." is the root's listing: the names directly at the root. A
// feature without a commit takes the map's, and "paths" may be left out.
// A map of another schema, with an unknown key, that does not decode, or
// whose commit differs from the other's is refused with ErrMaps.
//
// # Input and output
//
// Load reads the two files from a directory, and ParseReads and
// ParseFeatures decode one file alone, as a recorded run writes
// features.json. Fetch lists and downloads
// the selection-maps-<commit> GitHub Actions artifact through gh, trying
// each given commit newest first and taking the first that also has a
// coverage-baseline-<commit> artifact; Artifact finds one artifact by
// name. Nothing is written.
//
// # Dependencies
//
// The standard library, and gh on PATH for Command.
package maps
