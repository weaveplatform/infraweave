// Package fipsgate records and validates the certified FIPS shards a pull
// request must pass. Receipts identify the tested Git tree, workflow run
// and attempt.
//
// # Input and output
//
// The command reads workflow job results, local coverage evidence and
// downloaded receipts. It writes execution receipts and a gate summary.
//
// # Dependencies
//
// Cobra defines the command. The lab's journal and scenario packages
// write the receipts and read the Cucumber evidence.
package fipsgate
