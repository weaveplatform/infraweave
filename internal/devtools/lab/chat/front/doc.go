// Package front is what a chat service reaches of the server that
// infraweave-lab chat runs: the public address forwards to it, and it passes
// on only what Slack and Microsoft Teams send and the return from Slack's
// consent page. Everything else of the server stays private to the machine.
//
// # Input and output
//
// New takes the server's address and a function that answers an API token.
// Handler serves the requests, and adds the token to the return from Slack,
// because the operator's browser has no session of that account. Requests are
// what came in: the kind, the first word or the button, the channel and how
// the server answered, never a name, a person or a text. Hold makes the answer
// to the next button late, as a slow network does. The package logs nothing.
//
// # Dependencies
//
// chi and the standard library.
package front
