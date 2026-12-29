// Package terraform runs one owned Terraform stage: a committed root
// applied from a private directory that holds the stage's provider data,
// variables, saved plan, log and, on the local backend, its state. Init
// initializes the root against the local backend or a remote backend's
// configuration without changing its lock file, and refuses a root that
// declares no backend block of the stage's type: on the local backend
// one whose state Terraform would keep outside the stage's directory,
// and on a remote backend one of another type than its BackendType;
// Plan writes the variables and a saved plan; Apply applies exactly that
// plan, refusing one that changed since; PlanSummary names what the plan changes,
// redacted, and no value; Output reads an output and Outputs every
// output, keeping the values out of the log; Up runs them in order with
// the stage's progress lines, writing the variables file before init and
// calling its hooks around the apply. Destroy destroys a stage only once
// VerifyStateOwner shows that every owner its state and variables name is
// the journal's. Version reads Terraform's version and refuses one that
// is not a stable release.
//
// Every command runs within a bound, 600 seconds unless the capability profile bounds an
// apply or a destroy, with Terraform's verbose logs and Go's FIPS-only mode
// off, and appends its output to the stage's log. A command that fails
// returns a Failure: the first error Terraform printed, with the first
// sentence of its detail, and the log excerpt around it, redacted, which
// the stage also prints as a progress line and a log group.
// Retryable is the one policy of which failures a later attempt can pass:
// a rate limit, for as long as the service asks, a service's or the
// network's failure, a resource the same command created that is not
// readable yet, a new identity that has not propagated, and a Cloud Run
// service whose instances were not counted as started. Retrier runs an
// operation again by it within the operation's bound.
//
// # Input and output
//
// A stage runs its Terraform executable through a command.Runner in its
// root, and reads and writes the files of its directory: the variables
// file and the saved plan readable by their owner alone. Its progress
// lines go to the evidence.Progress it is given. Terraform reaches its
// backend and providers; the package itself touches no network.
//
// # Dependencies
//
// internal/devtools/lab/command to run Terraform within its bounds,
// internal/devtools/lab/evidence for the redaction and progress lines, and
// internal/devtools/lab/journal for the owner label keys and the private
// JSON files.
package terraform
