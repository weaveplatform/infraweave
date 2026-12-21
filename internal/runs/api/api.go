package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// SourceFileLimit bounds repository files read for a run's configuration.
const SourceFileLimit = 1 << 20

// ErrFileTooLarge is a repository file exceeding SourceFileLimit. It is a
// configuration refusal, rather than a provider outage.
var ErrFileTooLarge = errors.New("runs: repository file exceeds 1 MiB")

// RunSources is what a run's handover and its end ask of the vcs domain,
// a back edge internal/app binds after it constructs that domain.
type RunSources interface {
	// File reads path at commit from acct's stack's repository. False means
	// no such file; ErrFileTooLarge means it exceeds SourceFileLimit.
	File(ctx context.Context, acct kernel.AccountID, stack kernel.ULID, commit, path string) ([]byte, bool, error)
	// Source is where acct's run fetches commit of stack from, with the
	// credential it fetches with, minted for the run alone where the
	// provider narrows one. It joins the transaction ctx carries, so a
	// handover that fails keeps no record of a minted token.
	Source(ctx context.Context, acct kernel.AccountID, stack, run kernel.ULID, commit string) (Source, error)
	// Release revokes the credentials minted for acct's run, in a job the
	// transaction ctx carries enqueues once per run.
	Release(ctx context.Context, acct kernel.AccountID, run kernel.ULID) error
}

// ModuleRunSources is where a module's run fetches its source from, a
// back edge internal/app binds after it constructs the vcs domain.
type ModuleRunSources interface {
	// Source is where acct's run fetches commit of module from, with the
	// credential it fetches with, and the module's project root as Root.
	// It joins the transaction ctx carries, as RunSources.Source does.
	Source(ctx context.Context, acct kernel.AccountID, module, run kernel.ULID, commit string) (Source, error)
}

// Source is a run's source: the HTTPS Git URL its worker fetches the
// run's commit from, and the credential it fetches with, nil for a
// repository reached with none, as raw Git's is.
type Source struct {
	URL        string
	Credential *SourceCredential
	// Root is the repository directory that becomes the checkout's root:
	// a module's project root, empty for a stack's run.
	Root string
}

// SourceCredential is the token a run's worker fetches its source with,
// over git's HTTPS basic auth as Username. Narrowed is true for a token
// minted to read the run's repository alone. It is secret material: the
// handover seals it, and its String, GoString and LogValue leave the
// token out, so a log, an error or an event that formats it never
// carries the token.
type SourceCredential struct {
	Username string
	Token    []byte
	Narrowed bool
}

// String is c without its token.
func (c SourceCredential) String() string {
	return fmt.Sprintf("source credential of %s (narrowed %t)", c.Username, c.Narrowed)
}

// GoString is c without its token.
func (c SourceCredential) GoString() string { return c.String() }

// LogValue is c without its token.
func (c SourceCredential) LogValue() slog.Value {
	return slog.GroupValue(slog.String("username", c.Username), slog.Bool("narrowed", c.Narrowed))
}

// StateLock is the lock on its stack's state that a run may take.
type StateLock int

const (
	// StateLockNone grants no lock.
	StateLockNone StateLock = iota
	// StateLockShared grants a lock that other shared holders hold too,
	// as runs that only read the state do.
	StateLockShared
	// StateLockExclusive grants a lock no other run holds, as a run that
	// writes the state needs.
	StateLockExclusive
)

// StateGrant is what a run may do with a stack's managed state in the
// run's current state; one with Read, Lock and Write unset grants nothing.
// Account and Stack are the run's account and its own stack whenever some
// account has the run; the state domain scopes its rows and a stack's
// slug by Account, so no part of a request's URL chooses the account it
// reaches. On another stack's state a run may at most read, as its stack's
// bindings and the stack's external access, which the state domain
// decides, allow. TriggeredBy is the login or trigger that created the
// run, which the state domain records with each lock the run takes and
// answers as the workspace's lockedBy.
//
// ref: decision 0010 § "Who may call what"
// ref: decision 0010 § "Storage"
type StateGrant struct {
	Account     kernel.AccountID
	Stack       kernel.ULID
	Read        bool
	Lock        StateLock
	Write       bool
	TriggeredBy string
}

// StateAccess decides a run's access to a stack's managed state, a
// forward edge internal/app hands the state domain.
type StateAccess interface {
	// Access answers run's grant on stack's state: the zero StateGrant
	// when no account has the run, one granting what the run's state
	// allows on its own stack, and on another stack Read alone, when the
	// run's state allows it a read. It reads the run on every call, so a
	// run that ends or stops loses its access at once, whatever its
	// token's expiry.
	Access(ctx context.Context, run, stack kernel.ULID) (StateGrant, error)
}

// StackRuns reads a stack's runs for a domain that changes the stack only
// while no run that may change it is under way, such as a state import, a
// forward edge internal/app hands the state domain.
type StackRuns interface {
	// Unended lists acct's stack's runs that have not ended, oldest first,
	// with their types and states, in the transaction ctx carries; none
	// for a stack acct lacks. A caller that holds the stack's row FOR
	// UPDATE reads every run there is, since a run's creation locks that
	// row first.
	Unended(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) ([]UnendedRun, error)
}

// ModuleRuns reads a module's runs for the domain that owns modules, a
// forward edge internal/app hands the registry.
type ModuleRuns interface {
	// Unended lists acct's module's runs that have not ended, oldest
	// first, with their types and states, in the transaction ctx carries;
	// none for a module acct lacks.
	Unended(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]UnendedRun, error)
	// Deleting deletes acct's module's runs, with their transitions and
	// the module's run lock, in the transaction ctx carries, which the
	// caller holds the module's row in; ErrModuleRunsActive, deleting
	// nothing, while one of them has not ended.
	Deleting(ctx context.Context, acct kernel.AccountID, module kernel.ULID) error
}

// ErrModuleRunsActive refuses the deletion of a module one of whose runs
// has not ended.
var ErrModuleRunsActive = errors.New("runs: the module has a run under way")

// ModuleRunViews renders a module's runs as the API serves a run, for the
// registry's routes, which have decided the caller's access to the
// module's space.
type ModuleRunViews interface {
	// Views are p's runs of module, in their order, each a JSON document
	// of the served Run schema: JSON, since this package cannot name the
	// generated API's types. ErrModuleRunNotFound when one of runs is no
	// run of module.
	Views(ctx context.Context, p kernel.Principal, module kernel.ULID, runs []kernel.ULID) ([]json.RawMessage, error)
}

// ErrModuleRunNotFound is a run that is no run of the module asked for.
var ErrModuleRunNotFound = errors.New("runs: no such run of the module")

// RunEnds tells which runs have not ended, for a domain that keeps what a
// run wrote until the run ends, such as state retention, which never
// deletes a version a run under way wrote; a forward edge internal/app
// hands the state domain.
type RunEnds interface {
	// NotEnded answers those of acct's runs that have not ended, in the
	// order of their IDs, in the transaction ctx carries. A run acct
	// lacks has ended, since only its stack's or its account's deletion
	// removes a run.
	NotEnded(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) ([]kernel.ULID, error)
}

// UnendedRun is a run that has not ended: its ID, its type, which tells a
// run that takes its stack's exclusive lock from one that never does, and
// its state.
type UnendedRun struct {
	ID    kernel.ULID
	Type  kernel.RunType
	State kernel.RunState
}

// UpdatedKind is the event the runs domain appends to the outbox each
// time a run changes state, its creation included.
//
// ref: decision 0015 § "One event model"
const (
	UpdatedKind    = "run_updated"
	UpdatedVersion = 1
)

// Updated is an UpdatedKind event's document, the notification policy's
// run_updated input: snake_case, with timestamps in nanoseconds since the
// Unix epoch. Username is nil when the server moved the run, and Note when
// the move carries none. Timer names the run.timers rule that moved the
// run, and is absent when none did.
//
// ref: report 19 § "Input documents"
// ref: decision 0008 § "Timeouts and timers"
//
//nolint:tagliatelle // notification policy input names policy_receipts
type Updated struct {
	State              kernel.RunState        `json:"state"`
	Username           *string                `json:"username"`
	Note               *string                `json:"note"`
	Timer              Timer                  `json:"timer,omitempty"`
	Run                UpdatedRun             `json:"run"`
	Stack              UpdatedStack           `json:"stack"`
	PolicyReceipts     []PolicyReceiptSummary `json:"policy_receipts"`
	PlanPolicyDecision *PlanPolicyDecision    `json:"plan_policy_decision"`
	// IsModule is true when Stack names the module a run belongs to
	// rather than a stack, and is absent for a stack's run.
	IsModule bool `json:"is_module,omitempty"`
}

// PlanPolicyDecision contains committed public plan messages for the current
// planning version. A newer planning entry clears the earlier decision.
type PlanPolicyDecision struct {
	Deny []string `json:"deny"`
	Warn []string `json:"warn"`
}

// PolicyReceiptSummary is the notification contract's committed evidence. It
// contains no raw decision, policy source, evaluation input or print output.
type PolicyReceiptSummary struct {
	Type    string   `json:"type"`
	Name    string   `json:"name"`
	Outcome string   `json:"outcome"`
	Flags   []string `json:"flags"`
}

// Timer is a run.timers rule, by its key under run.timers. The shorter
// rules notify; TimerMaxAge, which ends a run a month after its creation,
// never does.
//
// ref: report 08 § "Timers"
type Timer string

// The run.timers rules.
const (
	TimerPickupProposed Timer = "pickup_proposed"
	TimerPickupBlocking Timer = "pickup_blocking"
	TimerUnconfirmed    Timer = "unconfirmed"
	TimerConfirmed      Timer = "confirmed"
	TimerMaxAge         Timer = "max_age"
)

// UpdatedRun is the run an Updated event is about; TriggeredBy is nil
// when no login or trigger is recorded.
//
//nolint:tagliatelle // the names the notification policy's input sets
type UpdatedRun struct {
	ID             kernel.ULID     `json:"id"`
	Type           kernel.RunType  `json:"type"`
	State          kernel.RunState `json:"state"`
	Commit         UpdatedCommit   `json:"commit"`
	CreatedAt      int64           `json:"created_at"`
	UpdatedAt      int64           `json:"updated_at"`
	DriftDetection bool            `json:"drift_detection"`
	TriggeredBy    *string         `json:"triggered_by"`
	Flags          []string        `json:"flags"`
}

// UpdatedCommit is the commit the run works on.
//
//nolint:tagliatelle // the names the notification policy's input sets
type UpdatedCommit struct {
	Author    string `json:"author"`
	Hash      string `json:"hash"`
	Message   string `json:"message"`
	URL       string `json:"url"`
	Tag       string `json:"tag"`
	CreatedAt int64  `json:"created_at"`
}

// UpdatedStack is the run's stack, or the module a module-owned run
// belongs to: ID is its slug, as the policy input keeps it. A consumer
// that reads a stack by it tests Updated.IsModule first.
type UpdatedStack struct {
	ID   string      `json:"id"`
	ULID kernel.ULID `json:"ulid"`
	Name string      `json:"name"`
}

// UpdatedSchema is the JSON Schema of UpdatedVersion's documents. A later
// field of the policy input joins as an optional property, so documents
// of this version stay valid.
var UpdatedSchema = []byte(`{
	"type": "object",
	"required": ["state", "username", "note", "run", "stack"],
	"properties": {
		"state": {"type": "string", "minLength": 1},
		"username": {"type": ["string", "null"]},
		"note": {"type": ["string", "null"]},
		"is_module": {"type": "boolean"},
		"timer": {"enum": ["pickup_proposed", "pickup_blocking", "unconfirmed", "confirmed",
			"max_age"]},
        "plan_policy_decision": {
            "type": ["object", "null"],
            "required": ["deny", "warn"],
            "properties": {
                "deny": {"type":"array", "items":{"type":"string"}},
                "warn": {"type":"array", "items":{"type":"string"}}
            }, "additionalProperties": false
        },
		"policy_receipts": {
			"type": "array",
			"items": {
				"type": "object", "required": ["type", "name", "outcome", "flags"],
				"properties": {
					"type": {"type":"string"}, "name": {"type":"string"},
					"outcome": {"type":"string"},
					"flags": {"type":"array", "items":{"type":"string"}}
				}, "additionalProperties": false
			}
		},
		"run": {
			"type": "object",
			"required": ["id", "type", "state", "commit", "created_at", "updated_at",
				"drift_detection", "triggered_by"],
			"properties": {
				"id": {"type": "string", "minLength": 26, "maxLength": 26},
				"type": {"enum": ["PROPOSED", "TRACKED", "TASK", "TESTING", "DESTROY"]},
				"state": {"type": "string", "minLength": 1},
				"commit": {
					"type": "object",
					"required": ["author", "hash", "message", "url", "tag", "created_at"],
					"properties": {
						"author": {"type": "string"},
						"hash": {"type": "string"},
						"message": {"type": "string"},
						"url": {"type": "string"},
						"tag": {"type": "string"},
						"created_at": {"type": "integer"}
					}
				},
				"created_at": {"type": "integer"},
				"updated_at": {"type": "integer"},
				"drift_detection": {"type": "boolean"},
				"flags": {"type":"array", "items":{"type":"string"}},
				"triggered_by": {"type": ["string", "null"]}
			}
		},
		"stack": {
			"type": "object",
			"required": ["id", "ulid", "name"],
			"properties": {
				"id": {"type": "string", "minLength": 1},
				"ulid": {"type": "string", "minLength": 26, "maxLength": 26},
				"name": {"type": "string"}
			}
		}
	}
}`)
