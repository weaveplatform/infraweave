package api

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// VersionFacts is an owner-supplied module version snapshot, the members
// every policy input that describes a version shares. Latest is whether it
// holds the module's highest ACTIVE number.
type VersionFacts struct {
	Commit    CommitFacts
	CreatedAt time.Time
	ID        string
	Number    string
	State     string
	Latest    bool
	TestRuns  []VersionTestRunFacts
}

// VersionTestRunFacts is one of a version's test runs, titled by its test
// case's name.
type VersionTestRunFacts struct {
	CreatedAt time.Time
	ID        string
	State     string
	Title     string
	UpdatedAt time.Time
}

// ErrReleaseGone is a released module version that is no longer there, nor
// is its module, once its trigger policies are evaluated.
var ErrReleaseGone = errors.New("policies: the released module version is gone")

// ModuleRelease is a released module version as its module's trigger
// policies read it: the module, by its facts and its space, the version,
// and the stacks of the module's account that consume the version that was
// the highest ACTIVE one before it, by ID.
type ModuleRelease struct {
	Module    ModuleFacts
	Space     kernel.ULID
	Version   VersionFacts
	Consumers []kernel.ULID
}

// ModuleReleases reads a release; the domain that keeps module versions
// implements it.
type ModuleReleases interface {
	// Release reads account's module's version as it is now;
	// ErrReleaseGone when the module or the version was deleted.
	Release(ctx context.Context, account kernel.AccountID, module, version kernel.ULID) (ModuleRelease, error)
}

// ModuleTriggerFacts is a module's release as its trigger policies read
// it: the module, the released version and the stacks that consume the
// version that was the highest ACTIVE one before it, one list for every
// policy attached to the module.
type ModuleTriggerFacts struct {
	Account kernel.AccountID
	Module  ModuleFacts
	Version VersionFacts
	Stacks  []TriggerStackFacts
}

// ModuleTriggerInputBuilder projects a module's release into the published
// trigger input, which then has no run and no stack.
type ModuleTriggerInputBuilder interface {
	BuildModuleTriggerInput(context.Context, ModuleTriggerFacts) (json.RawMessage, error)
}

// InternalErrors records a failure a caller of the evaluator finds in a
// decision after the evaluation answered it, such as a trigger's target no
// policy reaches, as the event the evaluator appends for its own failures.
type InternalErrors interface {
	// Record appends e on its target module's space, in the transaction
	// ctx carries; ErrTarget for a target of another kind, and ErrNoModule
	// for a module account lacks.
	Record(ctx context.Context, account kernel.AccountID, e InternalError) error
}
