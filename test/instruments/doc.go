// Package instruments reads the lists of metrics that infraweave's processes
// serve, and names an OpenTelemetry instrument as Prometheus does.
//
// The tests that start a server, a launcher and a worker controller hold what
// each registers to the lists, and the test of the shipped dashboard and alert
// rules holds their queries to them, so that a renamed instrument can't leave
// an alert that never fires.
//
// ref: decision 0017 § "Shipped monitoring"
//
// # Input and output
//
// It reads deploy/monitoring/instruments, one metric per line: its name on
// /metrics, its type and its labels.
//
// # Dependencies
//
// It imports internal/platform/testkit/repofiles for the files and prometheus/otlptranslator, which
// the metrics' exporter names them with.
package instruments
