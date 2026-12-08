// Package localtestcontainers is the local-testcontainers infrastructure: the acceptance suite
// starts each dependency a scenario's tags name on the runner's Docker
// through testcontainers, so the infrastructure provisions, hands over and
// removes nothing. Its suites run TestAccFeatures.
//
// # Input and output
//
// None: every method returns at once without reading or writing anything.
//
// # Dependencies
//
// internal/devtools/lab/testinfrastructure for the interface it implements,
// internal/devtools/lab/journal and test/deps for the empty journal,
// cleanup and manifest it returns.
package localtestcontainers
