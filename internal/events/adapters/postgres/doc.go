// Package postgres stores event deliveries, the routed events they send, each
// account's worker usage assessment, its notification inbox, its
// webhooks, its Slack app and workspace, its Teams bot and teams, and of each
// chat system the messages posted there, the channels subscribed to a stack or
// module and what was asked from them, in PostgreSQL.
//
// # Input and output
//
// Insert joins the active transaction and reports whether the target was
// new, and Route the same for an event. Keep seals an event, its policy
// input and its rules, and Message opens them for one delivery. Settle ends
// a delivery once. Hold and Save keep an account's last worker usage
// assessment. Record counts a repeat on its open notification or inserts
// another, SearchInbox, SuggestInbox, CountOpen and CountOf read the inbox,
// Dismiss and DismissAll close entries, Audit records who did, and
// PruneInbox removes entries last seen before a time. The webhook methods
// keep endpoints with their secrets and header values sealed, and refuse a
// name, an ID or an owner's endpoint in use. NamedEndpoint and OwnedEndpoint open those secrets for a request,
// RecordAttempt and its reads keep what was sent and answered, sealed, and
// CountFailure and SwitchOff keep a webhook's failures in a row. The
// Slack methods keep an account's app and workspace with their secrets sealed,
// and TakeState answers an attempt to connect once. SlackChat and TeamsChat
// answer the store of one chat system's channels, in its own tables: OpenMessage makes
// sure of a message's row and HoldMessage locks it for one delivery, and
// Subscribe, Unsubscribe and Channels keep the channels that follow a stack or
// module. KeepRequest keeps a command or button once, sealed, HoldRequest locks
// it for one job and AnswerRequest ends it. Teams answers the store of an
// account's Teams bot, its secret sealed, of the codes that connect a team, each
// taken once, and of the teams with their channels, which HoldTeam keeps from
// changing while Microsoft is asked for them. Prune removes expired rows and Purge one account's. Event,
// policy and account references are plain columns; retained event
// identities intentionally outlive the outbox. Stream is the migration
// stream and SealedColumns its sealed columns.
//
// # Dependencies
//
// It implements the stores of the events port and of the inbox, webhooks,
// calling, connecting, joining, posting and chatting cores over platform/tx, crypt, audit and SQL, and the searches over
// platform/sql/search.
// It imports kernel, outbox for the event type, queue for the
// no-transaction refusal, and SQL integrity and migration packages. It
// imports no other domain.
package postgres
