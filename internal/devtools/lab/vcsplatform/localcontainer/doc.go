// Package localcontainer manages a single run-owned VCS provider container.
//
// # Input and output
//
// It accepts a run owner and the provider's container settings and reads back cleanup.
//
// # Dependencies
//
// It uses Docker through the lab command runner.
package localcontainer
