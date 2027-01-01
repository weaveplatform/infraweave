// Package outbound is the layer every outgoing HTTP request of a server
// process passes through on its way to another system.
//
// Transport names the Dependency a request goes to, counts and times the
// request on the meter Measure was given, and records a client span for it
// below the span of its context: the method, the host, the status and the
// error's text. Neither the metrics nor the span hold a path, query, header or
// body, each of which can hold a credential, and the system is sent no trace
// context. New, Client, Wrap and ForGCP make the transports and clients that
// callers need over it, so that no other package of the server makes its own.
//
// ref: decision 0017 § "Traces"
// ref: decision 0017 § "Outgoing dependencies"
//
// # Input and output
//
// It sends each request through the http.RoundTripper it is given and
// answers what that answered, unchanged. Spans go to the tracer provider of
// the request's context; without a span there, none is recorded. Before
// Measure nothing is counted.
//
// # Dependencies
//
// It imports the OpenTelemetry API and Google Cloud's API transport. The object
// stores, key services and signers, and each domain that calls another system,
// make their clients with it. egress's guarded transport goes inside it.
package outbound
