// Package journal reads and writes the records a suite run keeps in its
// directory: deployment.json, the journal of who owns the run's resources,
// and result.json and cleanup.json, what the run did and whether its
// cleanup verified that nothing it owned remains. The formats, the keys and
// the owner pattern are those test/terraform/lab/cloudlab.py, the managed
// cloud lab's coordinator, writes, so a journal one writes the other reads;
// testdata keeps the Python lab's journals as goldens.
//
// NewOwner makes a run's owner, iw-lab- and 32 hexadecimal digits, and
// CheckOwner refuses any other shape before an owner reaches a cleanup
// filter. Journal serialises a managed cloud run's concurrent stage
// updates and writes each at once.
//
// # Input and output
//
// Read, Write and ReadJSON, WriteJSON read and write JSON files in the
// directory they are given, each written readable by its owner alone.
// Nothing touches the network.
//
// # Dependencies
//
// internal/devtools/lab/evidence for owner-only files and the JSON layout,
// and the redactor of a journal's account identifiers.
package journal
