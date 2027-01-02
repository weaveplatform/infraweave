// Package streaming follows a run's log, a run, a stack's runs and a worker
// pool's queue on open connections, which each server holds for its own
// clients.
//
// # Input and output
//
// Service.Open admits a stream after the last message its client received,
// within the limits of the caller and of the server, and Stream.Run sends it
// to a Sink until its log is complete, its client is gone or reads too
// slowly, its credential ends, or the server stops. A run's log is read step
// by step, and everything else from the account's stored events. Watch wakes
// the streams that a notification may concern; each then reads what is
// stored, so a lost notification delays a message and never loses it.
//
// Each message is sent only after the caller's credential and access are
// checked again. A caller who lost access is sent nothing until it has access
// again, and an event of a space the caller may not read is left out.
//
// # Dependencies
//
// It imports the access and runs APIs, internal/kernel, and platform/outbox
// and platform/sql/notify. The domain's root binds the outbox, the log follower, the
// authorizer and the metrics; the domain's HTTP adapter is the Sink.
//
// ref: decision 0015 § "Event streams"
package streaming
