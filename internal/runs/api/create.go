package api

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// DedupMode is an internal trigger's creation rule. Human trigger operations
// keep their existing active-run reuse; this port chooses its rule explicitly.
type DedupMode string

const (
	// None always creates a fresh run, including when the same commit ran before.
	None DedupMode = "none"
	// OncePerCommit reuses any run of this stack, type and commit, in any state
	// and from any trigger. The check holds the stack's creation lock.
	OncePerCommit DedupMode = "once_per_commit"
)

var (
	// ErrNoTransaction refuses an internal write outside its caller's transaction.
	ErrNoTransaction = errors.New("runs: a run moves only in a transaction")
	// ErrCreationInput refuses an invalid internal creation request.
	ErrCreationInput = errors.New("runs: invalid creation request")
	// ErrLocalWorkspace refuses a local workspace on a run that is not a
	// module's TESTING run.
	ErrLocalWorkspace = errors.New("runs: a local workspace is tested only by a module's test run")
	// ErrCreationRefused marks a disabled, deleting or human-locked stack.
	ErrCreationRefused = errors.New("runs: creation refused by the stack")
	// ErrSupersedeInput refuses an incomplete internal superseding request.
	ErrSupersedeInput = errors.New("runs: invalid superseding request")
)

// Commit is the resolved repository commit an internal trigger supplies.
// The public port owns this value; conversion to another domain's metadata
// happens inside the runs hexagon.
type Commit struct {
	Hash        string    `json:"hash"`
	Tag         string    `json:"tag,omitempty"`
	URL         string    `json:"url,omitempty"`
	Message     string    `json:"message"`
	AuthorName  string    `json:"authorName"`
	AuthorLogin *string   `json:"authorLogin,omitempty"`
	Timestamp   time.Time `json:"timestamp"`
	Branch      string    `json:"branch,omitempty"`
}

// CreateRequest creates a tracked, proposed or task run of a stack, or a
// testing or task run of a module, on a resolved commit. Exactly one of
// Stack and Module names the run's owner.
// Commit.Branch remains the caller's source branch. TriggeredBy identifies the
// trigger, for example vcs/commit or the user who pressed a provider action;
// only a module's test run may leave it empty, for a run nobody triggered.
// BeforeCreate is an optional transactional admission check: it runs only after
// stack refusals and deduplication, immediately before a new run is inserted.
// It must use the supplied context for its database work and make no external
// calls. An error is returned unchanged through wrapping; no run is created.
type CreateRequest struct {
	Account kernel.AccountID
	Stack   kernel.ULID
	Type    kernel.RunType
	Commit  Commit
	// Commits are the hashes of every commit a push bundled into the run,
	// Commit's among them, oldest first; none for a run on Commit alone.
	Commits     []string
	TriggeredBy string
	// PolicyLockCaller is a stack-policy owner key, never a human caller key.
	// Ordinary internal triggers leave it empty.
	PolicyLockCaller string
	Priority         kernel.RunPriority
	Receipts         []PolicyReceipt
	// ExternalDependencies are the push decision's external dependency
	// IDs, each of 1 to 255 characters; the run waits in QUEUED until each
	// is marked FINISHED or SKIPPED, and fails once one is marked FAILED.
	ExternalDependencies []string
	Mode                 DedupMode
	BeforeCreate         func(context.Context) error
	// Task is a TASK run's command, which kernel.Task.Check bounds; set
	// exactly when Type is TASK.
	Task *kernel.Task
	// RuntimeConfig is a TRACKED run's custom runtime configuration as
	// CheckedRuntimeConfig.Stored holds it, nil for none, and Environment
	// its variables with their values, which the run keeps sealed as a
	// trigger's runtime configuration does.
	RuntimeConfig json.RawMessage
	Environment   []Variable
	// Note is the creation step's note, empty for none.
	Note string
	// DriftDetection marks a PROPOSED run that detects drift, which takes
	// Mode None. A pool takes such a run behind every other run of its
	// priority, and a pool whose drift detection run limit is 0 never
	// takes it: Create fails it in the creating transaction, with a note
	// saying why.
	DriftDetection bool
	// Module is the module a TESTING or TASK run belongs to, with the
	// settings its handover reads, since the runs domain cannot read the
	// registry; nil for a stack's run. Such a run takes Mode None.
	Module *Module
	// ConfigElements are a module's run's environment variables and
	// mounted files, resolved by the caller, which the run keeps sealed;
	// none for a stack's run, whose handover reads its stack's.
	ConfigElements []ConfigElement
	// Title is a module's run's title, such as its test case's name;
	// empty, the run is titled by its commit's message, as a stack's run
	// always is, which carries none.
	Title string
	// ExpectFailure is whether a module's test run is a negative test
	// case, one expected to fail; nil for a run that is no test case.
	ExpectFailure *bool
	// SkipNote, set on a module's test run only, creates the run QUEUED
	// and ends it SKIPPED with this note in the creating transaction, for
	// a test case whose dependency did not pass: it never runs.
	SkipNote string
	// LocalWorkspace is the uploads store's key of the local workspace a
	// module's test run tests in place of its commit's tree; empty for
	// every other run.
	LocalWorkspace string
}

// Module is a module as its run carries it: ID its ULID and Slug its ID
// as the API shows it, Space the space it belongs to and WorkerPool its
// private pool, nil for the public pool. TrackedCommit is the commit the
// module tracks when the run is created, zero when the caller knows none.
// ProjectRoot is the module's directory in its repository, and
// SparsePaths the paths a sparse checkout fetches.
type Module struct {
	ID                kernel.ULID `json:"id"`
	Slug              string      `json:"slug"`
	Name              string      `json:"name"`
	TerraformProvider string      `json:"terraformProvider"`
	// Provider is the module's VCS provider, such as GITHUB.
	Provider       string       `json:"provider,omitempty"`
	Space          kernel.ULID  `json:"space"`
	Labels         []string     `json:"labels"`
	Administrative bool         `json:"administrative"`
	WorkerPool     *kernel.ULID `json:"workerPool,omitempty"`
	Namespace      string       `json:"namespace,omitempty"`
	Repository     string       `json:"repository"`
	Branch         string       `json:"branch"`
	TrackedCommit  Commit       `json:"trackedCommit"`
	ProjectRoot    string       `json:"projectRoot,omitempty"`
	SparsePaths    []string     `json:"sparsePaths,omitempty"`
	WorkflowTool   string       `json:"workflowTool,omitempty"`
	RunnerImage    string       `json:"runnerImage,omitempty"`
}

// ConfigElement is an environment variable, or a file mounted at Name
// when FileMount is set, that a module's run receives. Value is the
// variable's value or the file's content, decoded, and secret material
// when WriteOnly is set; FileMode is a mounted file's octal mode,
// nil for the default, and Checksum the value's digest as the
// configuration domain answers it.
type ConfigElement struct {
	Name      string  `json:"name"`
	FileMount bool    `json:"fileMount"`
	WriteOnly bool    `json:"writeOnly"`
	FileMode  *string `json:"fileMode,omitempty"`
	Checksum  string  `json:"checksum"`
	Value     []byte  `json:"value"`
}

// CreatedRun identifies the new or existing run. Created is false only for a
// OncePerCommit duplicate; such a call invokes no admission check or side effect.
type CreatedRun struct {
	ID      kernel.ULID
	Created bool
}

// Creator is the forward creation port internal/app hands another domain.
// Create joins the transaction ctx carries, so its run, outbox and scheduling
// effects commit with the caller's queue fence and completion. The caller must
// roll back on an error after BeforeCreate succeeds.
type Creator interface {
	Create(ctx context.Context, request CreateRequest) (CreatedRun, error)
}

// Supersede asks workers to stop a branch's older proposed runs still planning.
// It joins the caller's transaction and reports newly recorded stop requests.
// Repeated requests preserve an existing stop, so a worker receives one signal.
type Supersede interface {
	Supersede(ctx context.Context, acct kernel.AccountID, stack kernel.ULID, branch, newHash string) (int, error)
}
