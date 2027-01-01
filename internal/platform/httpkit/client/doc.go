// Package client is the layer every outgoing HTTP request of a server
// process passes through on its way to another system.
//
// Transport names the Dependency a request goes to and records a client span
// for it below the span of its context: the method, the host, the status and
// the error's text. It records no path, query, header or body, each of which
// can hold a credential, and sends the system no trace context.
//
// ref: decision 0017 § "Traces"
//
// # Input and output
//
// It sends each request through the http.RoundTripper it is given and
// answers what that answered, unchanged. Spans go to the tracer provider of
// the request's context; without a span there, none is recorded.
//
// # Dependencies
//
// It imports the OpenTelemetry trace API. Each domain that calls another
// system wraps its HTTP client's transport in it.
package client
