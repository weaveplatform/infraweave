// Package destinations sends an account's audit trail to OpenTelemetry
// collectors.
//
// # Input and output
//
// Service saves, pauses, resumes, tests and deletes an account's
// destinations. Each change is recorded in the trail it concerns. An
// endpoint or headers are saved only once the endpoint took a test event.
//
// Service is also the shipping package's receiver of kind ToDestination: a
// batch of entries becomes one OTLP log request over HTTP with a protobuf
// body, a log record each. A destination whose collector keeps refusing it
// is paused, with what the collector answered, and reported in the inbox.
// Its place in the trail stays, so a resume sends what it missed.
//
// # Dependencies
//
// It imports the calling, shipping and webhooks core, internal/kernel,
// platform/audit and platform/internalerror, and OpenTelemetry's protocol
// types. The domain's root binds the store and the sender.
//
// ref: decision 0015 § "Destinations"
package destinations
