// Package traces reads the OpenTelemetry spans a run's workers and tool
// recorded, a page at a time, and writes those of a run that ended as one
// file that Jaeger opens.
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
// Export takes a lifecycle.ExportTraceKind job and stores the file beside
// the spans, as one of the run's observability artifacts, so it expires and
// is deleted as they are. JaegerFile answers where it downloads from.
//
// # Dependencies
//
// It reads the runs' storage and the run-observability store through the
// ports in Deps, and decodes OTLP's protobuf.
// The file is the JSON Jaeger's own query API answers and its UI uploads.
//
// ref: decision 0008 § "Logs and artifacts"
package traces
