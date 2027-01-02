// Package monitoringfiles tests the files of deploy/monitoring: the Grafana
// dashboard, the Prometheus alert rules and the OpenTelemetry Collector's
// configuration.
//
// A query may name only a metric, and only its labels, that the lists under
// deploy/monitoring/instruments or the accounts' scrape have, so that an alert
// on a metric that infraweave doesn't serve can't ship.
//
// ref: decision 0017 § "Shipped monitoring"
//
// # Input and output
//
// Its tests read deploy/monitoring, docs/implementation/monitoring.md and the
// list of the accounts' metrics in platform/observe. The package has no code.
//
// # Dependencies
//
// Its tests import test/instruments, internal/platform/testkit/repofiles and Prometheus' own parsers
// of queries and rule files.
package monitoringfiles
