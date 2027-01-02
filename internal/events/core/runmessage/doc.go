// Package runmessage is the message a chat channel shows of a run: what it
// says and which buttons it offers in each state. It knows no chat system,
// so every one shows the same.
//
// # Input and output
//
// Of takes a run's card, the stack or module it belongs to, and the changed
// resources when the message shows them. It answers a Message whose text is
// plain: a chat system's adapter escapes and lays it out.
//
// # Dependencies
//
//   - internal/runs/api: the run's card and changed resources
package runmessage
