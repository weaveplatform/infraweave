// Package journal reads and writes the records an infraweave-lab run keeps in its
// directory: deployment.json, the journal of who owns the run's resources,
// and result.json and cleanup.json, what the run did and whether its
// cleanup verified that nothing it owned remains. testdata keeps a golden
// journal of each kind, which this package writes byte for byte.
//
// NewOwner makes a run's owner, iw-lab- and 32 hexadecimal digits, and
// CheckOwner refuses any other shape before an owner reaches a cleanup
// filter. ShortID, the first 10 hexadecimal digits of the owner's SHA-256,
// names what a run derives from its owner. Journal serialises a managed
// cloud run's concurrent stage updates and writes each at once, sending
// each to its Mirror when one is set; RecordIssuer writes the issuer of
// the deployment's Dex with the stage that runs it in one write, and Open
// takes up a journal already written, for a teardown's updates. Decode
// reads a journal a run-state store kept. SourcesRepository names a run's
// source repository in the test organization, infraweave-lab-<owner>-sources,
// and SourcesOwner reads the owner back from such a name and refuses every
// other: the name is the repository's one owner marker.
//
// # Input and output
//
// Read, Write and ReadJSON, WriteJSON read and write JSON files in the
// directory they are given, each written readable by its owner alone.
// Nothing touches the network: a Mirror is the caller's function.
//
// # Dependencies
//
// internal/devtools/lab/evidence for owner-only files and the JSON layout,
// and the redactor of a journal's account identifiers.
package journal
