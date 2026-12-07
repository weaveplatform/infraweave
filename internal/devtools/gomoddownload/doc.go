// Package gomoddownload downloads the Go modules a CI job builds from,
// before the job builds from the module cache alone. A dropped connection
// to the module proxy fails one attempt, not the job: each download is tried
// three times, 10 s and then 30 s apart.
//
// # Input and output
//
// Download starts the go command: go mod download for the main module, then
// go install -n for each package@version tool it is given, in order, with
// GOWORK=off. The module download's output goes to standard error, and a
// tool's only when it fails. A failed attempt that will be retried writes a
// ::warning:: line; a command that fails every attempt writes a ::error::
// line and stops the run, and tools/gomoddownload then exits 1.
//
// # Dependencies
//
// The standard library alone. The tool runs before any module is in the
// cache, and a third-party import would need the download it performs.
package gomoddownload
