// Package metrics records committed sink delivery outcomes through
// OpenTelemetry. It installs no exporter or global meter provider.
//
// # Input and output
//
// Opened and Ended count infraweave.events.streams and
// infraweave.events.streams_ended, with the kind of stream and why it ended.
// New takes a meter and creates infraweave.events.deliveries. Add records the
// commit_checks sink with delivered or skipped outcomes, after the enclosing
// transaction commits.
//
// # Dependencies
//
// It implements the events port's and the streaming core's Metrics with the OpenTelemetry metric API and
// bounded attributes. The domain's root supplies the process’s meter; the delivery
// core owns when outcomes commit.
package metrics
