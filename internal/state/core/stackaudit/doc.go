// Package stackaudit records the audit entries of a stack's state: Record
// adds the ID and name the API gives the stack, so an entry names it as the
// API does.
//
// # Input and output
//
// Record reads the stack through port.Stacks and writes the entry through
// port.Store, in the transaction its context carries.
//
// # Dependencies
//
// It imports internal/kernel and state/core/port.
package stackaudit
