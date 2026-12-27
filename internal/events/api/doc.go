// Package api declares the events the events domain itself raises, and
// their documents.
//
// # Input and output
//
// WorkerUsageKind is raised when an account's use of its workers reaches
// the threshold of the installation's limit. WorkerUsage is its document
// and WorkerUsageSchema the document's JSON Schema. NotificationCreatedKind,
// NotificationCreated and NotificationCreatedSchema are the same for an entry
// of the notification inbox that opened or occurred again.
//
// # Dependencies
//
// Nothing. The events domain raises both kinds and routes the first, and its
// assembly registers their schemas on the outbox.
package api
