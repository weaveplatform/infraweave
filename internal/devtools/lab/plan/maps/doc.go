// Package maps reads the selection map each pull request's run records and
// main publishes: reads.json, the read map, what each package's tests read
// from the repository. It is strict JSON of Schema 3 with the commit it
// belongs to:
//
//	{"schema": 3, "commit": "<40 hex>",
//	 "reads": {"<package dir>": {"files": ["<path>"], "dirs": ["<dir>"]}}}
//
// Paths are relative to the repository. The directory "." is the root's
// listing: the names directly at the root. A map of another schema, with an
// unknown key or that does not decode is refused with ErrMaps.
//
// # Input and output
//
// Load reads reads.json from a directory and ignores any other file there;
// Parse and ParseReads decode the file's bytes. Fetch lists and downloads
// the selection-maps-<commit> GitHub Actions artifact through gh, trying
// each given commit newest first and taking the first that also has a
// coverage-baseline-<commit> artifact, and refuses an artifact that holds
// any file but reads.json; Artifact finds one artifact by name. Nothing is
// written.
//
// # Dependencies
//
// The standard library, and gh on PATH for Command.
package maps
