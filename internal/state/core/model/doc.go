// Package model holds the types the state domain's areas share: a stack's
// Workspace and the Target that names it, a Lock held on it and its Version,
// with what a search of each filters and sees.
//
// # Input and output
//
// None; it declares types, and derives a workspace's display name and holder
// from its fields.
//
// # Dependencies
//
// It imports internal/kernel, state/api and stacks/api.
package model
