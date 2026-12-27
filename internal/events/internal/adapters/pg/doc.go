// Package pg stores event deliveries, the routed events they send and each
// account's worker usage assessment in PostgreSQL.
//
// # Input and output
//
// Insert joins the active transaction and reports whether the target was
// new, and Route the same for an event. Keep seals an event, its policy
// input and its rules, and Message opens them for one delivery. Settle ends
// a delivery once. Hold and Save keep an account's last worker usage
// assessment. Prune removes expired rows and Purge one account's. Event,
// policy and account references are plain columns; retained event
// identities intentionally outlive the outbox. Stream is the migration
// stream and SealedColumns its sealed columns.
//
// # Dependencies
//
// It implements the events port's stores over platform/tx, crypt and SQL.
// It imports kernel, outbox for the event type, queue for the
// no-transaction refusal, and SQL integrity and migration packages. It
// imports no other domain.
package pg
