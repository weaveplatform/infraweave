// Package api declares the events the events domain itself raises, and
// their documents.
//
// # Input and output
//
// WorkerUsageKind is raised when an account's use of its workers reaches
// the threshold of the installation's limit. WorkerUsage is its document
// and WorkerUsageSchema the document's JSON Schema.
//
// # Dependencies
//
// Nothing. The events domain raises and routes the kind, and its assembly
// registers the schema on the outbox.
package api
