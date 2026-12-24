// Package evidence keeps what a capability profile run publishes free of what it must
// not: account identifiers, private keys and the secrets the run was
// handed. A Redactor replaces each identifier, whole or truncated, with its key in brackets and
// each secret, in its raw, JSON-escaped and base64 forms, with a marker;
// Scrub also removes every PEM private key block, and ScrubError scrubs an
// error's message. IdentifiersIn reads the account identifiers a
// configuration value names, and Truncated matches one whole or cut short. Publish writes redacted evidence; Progress prints
// scrubbed, timestamped lifecycle lines and GitHub Actions log groups.
//
// Private files are their owner's alone: WritePrivate creates files with
// mode 0600 and Publish an evidence directory with 0700, and ReadPrivate
// refuses an input file that others may read, that is not regular, or that
// exceeds 16 KiB.
//
// # Input and output
//
// Publish and WritePrivate write below the directory they are given;
// ReadPrivate reads the one file it is given; Progress writes to the
// io.Writer it is given. Nothing touches the network.
//
// # Dependencies
//
// The standard library alone. internal/devtools/lab and its journal build
// on it.
package evidence
