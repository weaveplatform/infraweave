// Package traces reads the OpenTelemetry spans a run's workers and tool
// recorded, a page at a time.
//
// Each state of a run has at most one object of spans, which its runner
// uploads before it reports the state. Every object of one execution holds
// its root span as it was so far, so a span that several objects hold is
// read as the longest-lasting of them names it. A tool's span is typed by its
// name and attributes, and is in the state whose object holds it.
//
// # Input and output
//
// Spans takes a caller, a run's ID and a filter and returns a page of the
// matching spans, oldest first, with how many match in all. An unknown run is
// read.ErrNotFound, a malformed token ErrToken, and a database or object store that can't be read kernel.ErrUnavailable. A
// state's object that its store's retention removed is left out.
//
// # Dependencies
//
// It reads the runs' storage and the run-observability store through the
// ports in Deps, and decodes OTLP's protobuf.
//
// ref: decision 0008 § "Logs and artifacts"
package traces
