package api

import (
	"context"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// The types of a dependency reference: how the dependant's run receives
// the referenced output. A FILE_MOUNT reference is stored as it is named
// and still reaches the run as an environment variable named by its
// input name.
//
// ref: report 18 § "4.1 Model"
const (
	ReferenceEnvironmentVariable = "ENVIRONMENT_VARIABLE"
	ReferenceFileMount           = "FILE_MOUNT"
)

// ReferenceSurface is the expression surface a reference's expression is
// written on, and ReferenceValue and ReferenceOutputs its variables: the
// referenced output as the tool wrote it, of any JSON type, and every
// output of the upstream stack by name. The stacks domain declares the
// surface; the runs domain evaluates it when it hands a run its inputs.
//
// ref: decision 0024 § "Surfaces and their variables"
const (
	ReferenceSurface = "output-reference"
	ReferenceValue   = "value"
	ReferenceOutputs = "outputs"
)

// Dependency is an edge of an account's stack dependency graph: Stack,
// the dependant, depends on DependsOn, its upstream. TriggerAlways runs
// the dependant after every upstream run, whether or not a referenced
// output changed, and References map the upstream's outputs to the
// dependant's inputs, by input name.
type Dependency struct {
	ID            kernel.ULID
	Stack         Stack
	DependsOn     Stack
	TriggerAlways bool
	References    []Reference
}

// Reference maps the upstream output OutputName to the dependant's input
// InputName, of Type, a Reference* constant. TriggerAlways runs the
// dependant after every upstream run whether or not the output changed,
// and Expression, when it is not nil, is the CEL source over value and
// outputs whose result the dependant receives in place of the output.
// AddedAt is when the reference was added, zero until it is stored: a
// reference added since the dependant last finished a run triggers its
// next one.
type Reference struct {
	ID            kernel.ULID
	OutputName    string
	InputName     string
	Type          string
	TriggerAlways bool
	Expression    *string
	AddedAt       time.Time
}

// StackDependencies is what other domains read of an account's stack
// dependency graph. Each method joins the transaction its context
// carries, so a caller that holds a stack's row reads the graph as its
// own writes leave it.
type StackDependencies interface {
	// DependsOn lists the dependencies of each of ids, its upstreams, by
	// upstream slug; a stack with none is left out.
	DependsOn(ctx context.Context, acct kernel.AccountID, ids []kernel.ULID) (map[kernel.ULID][]Dependency, error)
	// DependedOnBy lists the dependencies on each of ids, its direct
	// dependants, by dependant slug; a stack with none is left out.
	DependedOnBy(ctx context.Context, acct kernel.AccountID, ids []kernel.ULID) (map[kernel.ULID][]Dependency, error)
	// Downstream lists every dependency reachable from ids by following
	// edges to dependants, each once: the transitive dependants of all of
	// ids together, so a stack shared by several is reached once.
	Downstream(ctx context.Context, acct kernel.AccountID, ids []kernel.ULID) ([]Dependency, error)
	// Upstream lists every dependency reachable from ids by following
	// edges to upstreams, each once.
	Upstream(ctx context.Context, acct kernel.AccountID, ids []kernel.ULID) ([]Dependency, error)
}
