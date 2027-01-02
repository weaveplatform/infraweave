// Package audit is the write path of the audit trail: every domain records
// an entry of the account's trail in the transaction of the change it
// describes, so an entry exists exactly when the change does. It also names
// what is recorded: a constant for each action, those of the API's
// operations generated from the served specification, with the resource and
// event type of each, and ActorOf, who did it.
//
// Change records what a principal did to a resource, which is all that most
// operations need; Enter answers the entry as well, and Draft only what it
// would be. WithRequest puts the request's body and address on the
// context and WithDetails fields of the body, for the entries recorded under
// it. Record takes a kernel.AuditEntry, refuses one without its account,
// actor, action, event type or affected resource (ErrEntry) or made
// outside a transaction (ErrNoTransaction), assigns its ID, and inserts it.
// RecordOrganization does the same for a kernel.OrganizationAuditEntry,
// the organization's own trail of changes with no account. SetMeter counts
// the entries of accounts once their changes commit. The trails'
// search, retention and ordered shipping are built on the same tables by the
// events domain.
//
// ref: decision 0015
//
// # Input and output
//
// It writes the platform stream's audit_trail_entries and
// organization_audit_trail_entries tables through the
// transaction on the context and reads nothing. Resource metadata is stored
// as the JSON given, and Body with each field the API marks writeOnly
// replaced by its HMAC under the key SetSecretKey set. Database errors that
// mean PostgreSQL is unreachable are marked with kernel.ErrUnavailable. It
// logs nothing.
//
// # Dependencies
//
// It imports the OpenTelemetry metric API, platform/tx, platform/sql for the unavailable error, and
// internal/kernel for AuditEntry and ULIDs. The app calls WithRequest for
// each request of the API, and every domain records its own changes.
package audit
