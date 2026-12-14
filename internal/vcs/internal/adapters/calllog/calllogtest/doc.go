// Package calllogtest gives the call log's tests a clock they control, so
// whether a call counts as slow is decided by the test and never by how
// fast the machine ran it.
//
// # Input and output
//
// Elapsing returns a clock for calllog.Transport.Clock that reports each
// round trip as taking exactly the duration given: its first reading of a
// pair is the start and its second is the end.
//
// # Dependencies
//
// It uses only the standard library.
package calllogtest
