// Package api is what other domains read of the runs domain: Updated, the
// event the domain appends to the outbox each time a run changes state,
// with UpdatedSchema its document's schema and Timer the run.timers rule
// it names when a timer moved the run; DriftDetected, the event a drift
// detection run that finds drift appends as it finishes, with
// DriftDetectedSchema its schema, and DriftHook, which another domain
// implements to act on each drift detection run's finish in its
// transaction, given its Drift; TestHook, which another domain implements to
// hear how each module's test run ended, in the transaction that ends
// it, given its TestEnded; ParseHook, which another domain implements
// to hear how each module's PARSE run ended, with the metadata a
// finished one recorded, given its ParseEnded; DriftedResources, which reads the
// resources of a stack that drift detection marked drifted, each a
// DriftedResource with when drift was first detected on it; RunSources, what a handover and a
// run's end ask of the vcs domain, including bounded repository file reads,
// a back edge that domain implements; and
// StateAccess, which decides from a run's current state its StateGrant on
// a stack's managed state, the read, lock and write the state domain
// allows the run on its own stack, with who triggered the run, and the
// read alone on another's, which the access domain then decides as the
// run's stack; StackRuns, which lists a stack's runs that have not
// ended, each an UnendedRun with its type, for a domain that changes the
// stack only while it is idle; and RunEnds, which answers which of an
// account's runs have not ended, for a domain that keeps what a run wrote
// until the run ends; and CommitRuns, which reads minimal run identities on a
// stack's current or historical commit hashes without filtering type or state;
// CheckFacts reads minimal current state and plan facts for repository feedback,
// separately from HistoryAt's exact historical transition cutoff.
// PlanningLogs reads a bounded raw masked log tail of an exact PLANNING
// transition without execution configuration or signed object URLs.
// PhaseLogs reads the end of the masked log a run wrote when it was last in
// a state, as far as the transition its caller knows. LogFollower reads a
// run's whole masked log step by step, through each state it entered.
// RuntimeConfigs checks a custom runtime configuration as a run trigger
// does, answering it as a CheckedRuntimeConfig whose Variable values its
// caller keeps sealed, and shows a stored one as the API does, for a
// domain that keeps one for the runs it creates later. StateOutputs is
// what a dependant's handover reads of its upstream's state outputs, each
// a StateOutput, a back edge internal/app answers from the state
// domain's versions.
// Actions triggers, confirms and discards a run for a caller that is no HTTP
// request, as the operations do, and refuses with an ActionRefused in their
// words.
//
// # Input and output
//
// None; it declares types, interfaces and a JSON Schema.
//
// # Dependencies
//
// It imports the standard library and internal/kernel. The domains above
// runs in the declared graph import it, the vcs domain implements
// RunSources, the schedules domain DriftHook, internal/app StateOutputs
// over the state domain, and the runs domain implements StateAccess,
// StackRuns and RunEnds, CommitRuns, CheckFacts, PlanningLogs, PhaseLogs,
// LogFollower, RuntimeConfigs, DriftedResources and Actions.
package api
