// Package port declares what the state domain's areas ask of their
// surroundings: Store, its storage; Stacks and Authorizer, the stacks and
// access domains; Objects, the object stores; and Jobs, the queue.
//
// # Input and output
//
// None; it declares interfaces.
//
// # Dependencies
//
// It imports internal/kernel, internal/platform, state/core/model and the
// access and stacks domains' api. adapters/postgres implements Store.
package port
