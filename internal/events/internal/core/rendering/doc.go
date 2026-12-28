// Package rendering turns the text a notification policy returned, and the
// default text of a sink, into what is sent.
//
// Every string is a text template over event, the notification policy's
// input document, and logs(phase), the end of the log the event's run
// wrote in one of its phases. Only text a policy or a sink wrote is a
// template: a value it reads from the event is inserted as it is, and text a
// policy copied from the event holds the marks of expr.Literal, which are
// turned back once the rule is rendered. A sink whose text is markup says
// how an inserted value is escaped.
//
// ref: decision 0024 § "Surfaces and their variables"
// ref: decision 0015 § "HTTP delivery"
//
// # Input and output
//
// Surface declares the variables and the function to the expression
// registry. For takes one message and returns a Text, whose Render renders
// one string and Rule every string of the rule the policy returned. A
// template that cannot be rendered is a queue.Permanent error naming the
// string it is in; an unreadable log is the runs domain's own error, which
// a later attempt may not meet. Words is the default text of a kind of event.
//
// # Dependencies
//
// It imports internal/platform/expr, internal/platform/queue,
// internal/platform/internalerror, internal/kernel, the events, registry and
// runs APIs and the domain's port package.
package rendering
