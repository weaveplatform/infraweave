// Package trace reads the acceptance suite's progress traces while Go
// buffers a test's output: Take finds the first eight progress.jsonl
// files under a directory, in path order, and keeps of each the newest
// complete JSON object in its last 16 KiB, with only the fields at, event,
// scenario, uri, step, failed, seconds and exitCode, each a string cut to
// 240 runes, a number or a boolean. Request bodies, errors, nested values
// and a line still being written never reach the output. Watch prints a
// snapshot as one line, "acceptance progress " and JSON in the layout
// .github/accept_progress.py prints, at once and every 30 seconds.
//
// # Input and output
//
// Take reads the trace files below the directory it is given; Watch
// writes to the io.Writer it is given. Nothing is written to disk or
// touches the network.
//
// # Dependencies
//
// The standard library alone.
package trace
