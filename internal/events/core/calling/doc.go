// Package calling sends notifications to webhooks and keeps a log of what
// was sent and answered.
//
// # Input and output
//
// Service is the sink of webhook deliveries. Deliver builds the request of
// a policy's rule, or the event's default one for a webhook of a stack or
// module, signs it, sends it and answers what the delivery came
// to: delivered, tried again after a wait of its own, failed, or skipped
// because the webhook is switched off. A webhook whose deliveries keep
// failing is switched off and reported as an internal error that only the
// inbox shows. Log reads the attempts of a webhook a page at a time and
// one with its bodies, and removes old ones. No record holds a webhook's
// secrets, also when the endpoint's answer quotes them.
//
// # Dependencies
//
// It imports the domain's port contracts, router and webhooks core, the
// access, policies, registry, runs and stacks APIs, internal/kernel and
// platform/crypt, egress, internalerror, objectstore and queue. The domain's root
// binds the store, the object store and a transport that refuses blocked
// addresses.
//
// ref: decision 0015 § "HTTP delivery"
package calling
