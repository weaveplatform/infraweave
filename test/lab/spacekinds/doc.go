// Package spacekinds lists what keeps a space of a deployed server from
// being deleted: the kinds whose domains guard their space, each with its
// REST collections. The acceptance harness deletes what a scenario creates
// in them, and infraweave-lab lists and deletes in them what a scenario
// left, so both cover the kinds the product guards, which the package's
// test reads from the product's sources.
//
// # Input and output
//
// The list is constant; the package reads and writes nothing. Its test
// reads the product's Go sources.
//
// # Dependencies
//
// None but the standard library.
package spacekinds
