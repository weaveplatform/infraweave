// Package diagnostics measures where a finished run spent its time, compares
// it with its stack's recent runs and says what stands out.
//
// Measure turns the spans a run's worker recorded into Figures: how long each
// state, hook, resource, provider and module took. A run's length is the sum
// of its states', so the time it waited for a worker or a person isn't in
// it. Handle does so once for each run that ends, when its tool records
// spans, and stores the figures with an outcome and findings.
//
// A run is compared with the finished tracked runs of its stack that
// measured an apply. A duration is slow when it takes more than twice the
// 95th percentile of theirs and at least ten seconds longer.
//
// # Input and output
//
// Handle takes a lifecycle.MeasureKind job and stores a Record, which holds
// no figures when the run has no spans. Metrics takes a caller, a run's ID
// and a window of days and returns the run's figures beside the window's. An
// unknown run is read.ErrNotFound, one without figures ErrNoMetrics, and a
// window outside 1 to 90 days a *kernel.Invalid.
//
// # Dependencies
//
// It reads spans through package traces and stores through the port in Deps.
//
// ref: decision 0017 § "Run diagnostics"
package diagnostics
