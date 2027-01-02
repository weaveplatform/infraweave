// Package runfacts is the runs domain's core: Service, which answers the
// stack view's stacksapi.StackStatus, the run that holds each stack's run
// lock, the stack of a run, each stack's outputs, with no value for a
// sensitive one, the drift detection run that found each drifted
// stack's drift, which stacks need an approval, and what each stack's runs
// did to it, and is the domain's
// stacksapi.StackGuard,
// losing nothing on a stack's move and deleting a deleted stack's runs,
// with their transitions, and its run lock, tracked run, outputs and
// drift in the delete's transaction. It is the domain's
// runsapi.DriftedResources too, answering the resources of a stack that
// are marked drifted. It is also the domain's runsapi.StateAccess,
// granting a run reads and a shared lock on its stack's state while it
// plans, and writes under an exclusive lock while it applies, destroys or
// performs a task, from the state it reads the run in on each call, each
// lock it grants naming who triggered the run, the domain's
// runsapi.StackRuns, listing a stack's runs that have not ended with
// their types, and its runsapi.RunEnds, answering which of an account's
// runs have not ended. Store is its storage port.
//
// # Input and output
//
// None of its own: it reaches storage through Store.
//
// # Dependencies
//
// It imports runsapi, stacksapi and internal/kernel. The runs domain's
// root constructs it over the domain's postgres adapter.
package runfacts
