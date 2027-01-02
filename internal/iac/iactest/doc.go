// Package iactest is the contract suite every vendor under internal/iac
// passes. Run fails a test with each of Problems, which holds a vendor to
// the contract's cases and to the vendor's own: it is registered under its
// Kind; each Case refuses exactly the fields it names, each refusal with a
// reason clients branch on, a message and a pointer into the settings;
// ValidateSettings changes no input and answers the same from many
// goroutines at once as it does alone; and ParsePlan answers each
// PlanCase, the contract's and the vendor's recorded plans, with its plan
// or its error, refuses a plan past plan.MaxSize, and answers the same
// from many goroutines at once. Recorded and Drifted read a vendor's
// recorded plans into PlanCases: Drifted's hold the resources a refresh
// found changed outside the tool, beside the changes that repair them or,
// for a refresh-only plan, with no changes.
//
// ref: decision 0016
//
// # Input and output
//
// It calls the vendor it is given in memory. Recorded and Drifted read
// the recorded plan files of the directory they are given, relative to
// the module root, through internal/platform/testkit/repofiles under the caller's test.
//
// # Dependencies
//
// It imports the standard library, internal/iac, its plan package,
// internal/kernel and internal/platform/testkit/repofiles. Each vendor's tests import it.
package iactest
