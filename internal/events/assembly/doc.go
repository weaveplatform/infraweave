// Package assembly constructs the events hexagon after every domain whose
// events it reads. It subscribes the commit checks' consumer to the kinds
// VCS feedback names and the notification router to the kinds a
// notification policy reads.
//
// # Input and output
//
// New takes the primary database, the keyring, the outbox, VCS Feedback,
// the notification policies' evaluator and input builder, the readers of
// runs, their logs, accounts and worker samples, the expression registry,
// the settings, and an optional OpenTelemetry meter, clock and log. Surfaces
// is what that registry must declare for notification text. Jobs, Cron and Subscribe hand the
// process what it runs. Stream, Held and SealedColumns describe the owned
// tables, and RegisterEvents the kinds the domain raises.
//
// # Dependencies
//
// It imports its cores and adapters, the access, policies, runs, vcs and
// workers APIs, kernel and the platform packages those need. Only
// internal/app and cmd construct it.
package assembly
