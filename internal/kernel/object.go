package kernel

import "fmt"

// RunObjectKey is the key of the object named name that acct's run run
// stores in state at state version version: acct/run/STATE-version/name.
// The server records and signs the object under it, and the runner
// derives the object's content key from it before the server answers it,
// so both build it here and cannot disagree on an object's key.
//
// ref: decision 0005 § "Keys"
// ref: decision 0013 § "Sealed objects"
func RunObjectKey(acct AccountID, run ULID, state RunState, version int64, name string) string {
	return fmt.Sprintf("%s/%s/%s-%d/%s", acct, run, state, version, name)
}

// CPUProfileName is the name of a run's CPU profile of state, the
// observability object the runner uploads and the server signs, built
// here so the two cannot disagree on it.
//
// ref: decision 0008 § "Logs and artifacts"
func CPUProfileName(state RunState) string {
	return "cpu-" + string(state) + ".pprof"
}

// TraceName is the name of the spans a run's worker recorded in state, the
// observability object the runner uploads and the server reads, built here
// so the two cannot disagree on it.
//
// ref: decision 0008 § "Logs and artifacts"
func TraceName(state RunState) string { return "trace-" + string(state) + ".otlp" }

// The attributes the runner marks its own spans with, which the server
// reads a span's type and state by, and the span types.
const (
	SpanTypeAttribute  = "infraweave.span.type"
	SpanStateAttribute = "infraweave.run.state"
	// SpansDroppedAttribute is on a state's span when its object held more
	// than the largest the server takes: how many of the tool's spans the
	// runner left out.
	SpansDroppedAttribute = "infraweave.spans_dropped"
	// HookCommandAttribute is on a hook's span: its command line, cut when it
	// is long.
	HookCommandAttribute = "infraweave.hook.command"
	// ProviderCacheAttribute is on a state's span of a run that uses
	// OpenTofu: whether its environment names a provider plugin cache.
	ProviderCacheAttribute = "infraweave.provider_cache"

	SpanTypeRoot  = "INFRAWEAVE_ROOT"
	SpanTypeState = "INFRAWEAVE_STATE"
	SpanTypeHook  = "INFRAWEAVE_HOOK"
)
