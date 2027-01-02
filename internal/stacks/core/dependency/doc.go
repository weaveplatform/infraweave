// Package dependency is the stacks domain's dependency graph: Service
// creates, reads, changes and deletes an account's stack dependencies,
// each a dependant stack depending on the stack upstream of it, and the
// references that map an output of the upstream to an input of the
// dependant. The dependencies of an account form an acyclic graph:
// Create takes the account's lock, reads every edge, and refuses an edge
// whose Graph.Cycle is not empty as a *kernel.Invalid naming the cycle by
// slugs, at the edge's dependsOnStackId, so a batch holding a cycle
// stores nothing and two creates that together close one cannot both
// succeed. Creating, changing or deleting a dependency needs
// STACK_DEPENDENCIES_MANAGE on the dependant's space, and changing its
// references STACK_DEPENDENCIES_REFERENCES_MANAGE there, both of which
// SPACE_ADMIN covers, and that the caller may read the upstream, which
// answers as missing otherwise; a read needs both stacks
// readable, and a stack being deleted takes no new dependency, a
// *Deleting. A taken edge or input name is an *Exists. A dependency
// carries a version that each change of it or its references bumps,
// checked against a kernel.Expect. A reference's type defaults to
// ENVIRONMENT_VARIABLE and its expression is type-checked on save
// through the expr.Checker BindExpressions binds, on the Surface named
// "output-reference" whose variables are value, the output, and outputs,
// every output of the upstream; with no checker bound an expression is
// refused. Each write records a STACK_DEPENDENCY audit entry naming both
// stacks by ID and name. Views reads each stack's dependsOn,
// isDependedOnBy and transitive graph for the stack view, keeping only
// dependencies whose stacks the caller may read. SpaceOf and
// ReferenceSpaceOf are the accessapi.SpaceOf of the entities
// "stack_dependency" and "stack_dependency_reference", the dependant's
// space.
//
// # Input and output
//
// None of its own: it reaches PostgreSQL through its Store, in the
// transactions its tx.Beginner opens.
//
// # Dependencies
//
// It imports accessapi, stacksapi, the domain's core package,
// internal/kernel, platform/expr and platform/tx, and the standard
// library's context, encoding/json, errors, fmt, slices, strings and
// sync. The stacks domain's root constructs it over the postgres package's
// Dependencies.
package dependency
