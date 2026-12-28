// Package events checks what an account is told of its events by the real
// server: its policies' evaluations, its notification inbox and its webhooks.
//
// # Input and output
//
// Register installs the steps on the scenario's World.
//
// # Effects
//
// Steps read through the HTTP API. Those that must know that an event has
// been dealt with, or that change an installation's features, need the
// server's database or process and run only where the harness owns both.
//
// # Dependencies
//
// godog, the generated API types and the acceptance harness.
package events
