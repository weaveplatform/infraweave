// Package references resolves a stack's output references: what each
// upstream output a dependant's run receives becomes. Resolver's Resolve
// reads each upstream's outputs as its last successful tracked run with
// an apply phase kept them, and gives each reference the output's value
// as an environment variable holds it, or the result of the reference's
// CEL expression on the output-reference surface over value, the output,
// and outputs, the upstream's outputs as its current state version holds
// them, read through runsapi.StateOutputs, which internal/app answers
// from the state domain. A sensitive output reaches an expression's
// outputs only by a literal key, and only where its stack and worker pool
// let its value be kept; a value that carries one is sensitive. A
// reference whose output is not held with a value is Missing, which
// MissingError names as the run's failure does. A Value's Digest is what
// decides, when an upstream run ends, whether an expression's result
// changed since the dependant last ran.
//
// ref: report 18 § "4.5 Output references"
// ref: decision 0024 § "Surfaces and their variables"
//
// # Input and output
//
// New takes the Store the outputs are read through; SetVersions binds
// the runsapi.StateOutputs over the state domain and BindExpressions the
// expression registry, both after construction. Resolve takes an account
// and one stack's stacksapi.Dependency list and answers a Resolution, or
// a *kernel.Invalid for an expression that does not evaluate. Nothing is
// logged.
//
// # Dependencies
//
// It imports runsapi, stacksapi, platform/expr and internal/kernel. The
// runs domain's root constructs it over the postgres adapter and hands it
// to the dependency chain, which gates dependant runs and hands them
// their inputs.
package references
