// Package heartbeat keeps which server processes of the installation run, at
// which version and with which health checks failing.
//
// A process writes its row with Beat on a timer and deletes it with Stop as it
// ends. Seen answers the processes that wrote one lately, so a process that
// ended without stopping leaves the answer by itself. Beat also deletes the
// rows that such processes left.
//
// ref: decision 0017 § "The installation's status"
//
// # Input and output
//
// It reads and writes process_heartbeats, whose times are the database's, so
// clocks that differ between hosts hide no process.
//
// # Dependencies
//
// It imports platform/observe for the check results, platform/buildinfo for
// the version, platform/sql, platform/tx and internal/kernel. internal/app
// runs it.
package heartbeat
