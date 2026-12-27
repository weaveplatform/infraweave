// Package egress keeps requests to addresses an account chooses away from
// the network infraweave itself runs in.
//
// # Input and output
//
// New takes further address ranges to refuse and answers a Guard. Check
// refuses an address as a *Blocked: loopback, link-local and unspecified
// addresses always, cloud metadata among them, and whatever New was given.
// An IPv4 address inside an IPv6 one is checked as the IPv4 address it
// reaches. Transport is an HTTP transport whose every connection is checked
// on the address it is made to, after the name is resolved, so a name that
// resolves differently the next time gains nothing. It uses no proxy, which
// would connect in its place.
//
// # Dependencies
//
// It imports only the standard library.
//
// ref: decision 0015 § "HTTP delivery"
package egress
