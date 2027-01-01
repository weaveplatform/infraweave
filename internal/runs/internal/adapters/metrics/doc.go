// Package metrics records the runs domain's metrics: each transition and
// each ended run's duration as they commit, and the runs that wait for a
// worker, by pool, each time they are counted.
//
// # Input and output
//
// It records to the OpenTelemetry meter it is given and reads nothing. Its
// attributes are run types, states and worker pool IDs, never a run's ID.
//
// # Dependencies
//
// It implements lifecycle.Metrics over the OpenTelemetry metric API and
// platform/observe's Gauge, for runs/assembly.
package metrics
