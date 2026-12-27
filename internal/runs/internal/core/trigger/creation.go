package trigger

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/external"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/machine"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

var _ runsapi.Creator = (*Service)(nil)

// creationInput is nil when in is a creation Create may take: an
// ErrCreationInput for one it cannot, and ErrLocalWorkspace for a local
// workspace on a run other than a module's test run.
func creationInput(in runsapi.CreateRequest) error {
	if in.Account.IsZero() || in.Commit.Hash == "" || in.TriggeredBy == "" && (in.Module == nil || in.Type != kernel.RunTypeTesting) || !creationOwner(in) ||
		(in.Mode != runsapi.None && in.Mode != runsapi.OncePerCommit) || !creationShape(in) {
		return runsapi.ErrCreationInput
	}
	if len(in.Commits) > 0 && !slices.Contains(in.Commits, in.Commit.Hash) {
		return runsapi.ErrCreationInput
	}
	if in.LocalWorkspace != "" && (in.Module == nil || in.Type != kernel.RunTypeTesting) {
		return runsapi.ErrLocalWorkspace
	}
	if in.Priority != "" && !in.Priority.Valid() || in.PolicyLockCaller != "" &&
		(!strings.HasPrefix(in.PolicyLockCaller, stacksapi.PolicyLockPrefix) || in.PolicyLockCaller == stacksapi.PolicyLockPrefix) {
		return runsapi.ErrCreationInput
	}
	return nil
}

// Create is a trusted domain trigger, joining its caller's fenced transaction.
// It preserves the source branch and requires an explicit deduplication mode;
// the human Trigger operation keeps its existing authorization and reuse rules.
// A task, and a tracked run with a custom runtime configuration, always
// create a fresh run, so they take Mode None; the configuration's variables
// join the run's sealed overrides as a trigger's do.
func (s *Service) Create(ctx context.Context, in runsapi.CreateRequest) (runsapi.CreatedRun, error) {
	if !tx.In(ctx) {
		return runsapi.CreatedRun{}, runsapi.ErrNoTransaction
	}
	if err := creationInput(in); err != nil {
		return runsapi.CreatedRun{}, err
	}
	receipts, err := creationReceipts(in.Receipts)
	if err != nil {
		return runsapi.CreatedRun{}, err
	}
	if s.d.Spaces == nil {
		return runsapi.CreatedRun{}, fmt.Errorf("%w: run creation has no owner holder", kernel.ErrUnavailable)
	}
	space, err := s.creationSpace(ctx, in)
	if err != nil {
		return runsapi.CreatedRun{}, err
	}
	if err := s.d.Spaces.Hold(ctx, in.Account, space); err != nil {
		return runsapi.CreatedRun{}, err //nolint:wrapcheck // the access domain names the owner refusal
	}
	var overrides []lifecycle.Override
	for _, v := range in.Environment {
		overrides = append(overrides, lifecycle.Override{Name: v.Name, Value: v.Value})
	}
	run, created, err := s.d.Lifecycle.Create(ctx, lifecycle.NewRun{
		Account: in.Account, Stack: in.Stack, Type: in.Type, Commit: stacksapi.Commit(in.Commit), Commits: in.Commits,
		Actor:    lifecycle.Actor{Caller: in.PolicyLockCaller, Login: in.TriggeredBy},
		Priority: in.Priority, Receipts: receipts, Task: in.Task, Note: in.Note,
		RuntimeConfig: in.RuntimeConfig, Overrides: overrides, DriftDetection: in.DriftDetection,
		ExternalDependencies: in.ExternalDependencies,
		AlwaysCreate:         in.Mode == runsapi.None, OncePerCommit: in.Mode == runsapi.OncePerCommit,
		BeforeCreate: in.BeforeCreate,
		Module:       in.Module, ConfigElements: in.ConfigElements, Title: in.Title,
		ExpectFailure: in.ExpectFailure, LocalWorkspace: in.LocalWorkspace,
	})
	if errors.Is(err, lifecycle.ErrDisabled) || errors.Is(err, lifecycle.ErrDeleting) || errors.Is(err, lifecycle.ErrLocked) {
		return runsapi.CreatedRun{}, fmt.Errorf("%w: %w", runsapi.ErrCreationRefused, err)
	}
	if err != nil {
		return runsapi.CreatedRun{}, err //nolint:wrapcheck // the lifecycle or admission check names the refusal
	}
	if created && run.DriftDetection {
		if err := s.driftDisabled(ctx, run); err != nil {
			return runsapi.CreatedRun{}, err
		}
	}
	if created && in.SkipNote != "" {
		if _, err := s.d.Lifecycle.Transition(ctx, lifecycle.Request{
			Account: run.Account, Run: run.ID, Version: run.Version, To: kernel.RunStateSkipped,
			Driver: machine.DriverScheduler, Note: in.SkipNote,
		}); err != nil {
			return runsapi.CreatedRun{}, err //nolint:wrapcheck // the lifecycle names the move
		}
	}
	return runsapi.CreatedRun{ID: run.ID, Created: created}, nil
}

// creationOwner reports whether in names exactly one owner its type
// fits: a stack's tracked, proposed or task run, or a module's testing,
// task or parse run, which always creates a fresh run and alone carries
// configuration elements and a title. A module's runs are its test cases,
// its tasks and the runs that parse its versions' metadata.
//
// ref: decision 0008 § "The state machine is the authority"
// ref: report 15 § 5.1
func creationOwner(in runsapi.CreateRequest) bool {
	if m := in.Module; m != nil {
		return in.Stack.IsZero() && !m.ID.IsZero() && !m.Space.IsZero() && m.Slug != "" &&
			(in.Type == kernel.RunTypeTesting || in.Type == kernel.RunTypeTask || in.Type == kernel.RunTypeParse) &&
			in.Mode == runsapi.None
	}
	return !in.Stack.IsZero() && len(in.ConfigElements) == 0 && in.Title == "" &&
		(in.Type == kernel.RunTypeTracked || in.Type == kernel.RunTypeProposed || in.Type == kernel.RunTypeTask)
}

// creationSpace is the space in's run is created in, which creation
// holds: its module's as in carries it, or its stack's.
func (s *Service) creationSpace(ctx context.Context, in runsapi.CreateRequest) (kernel.ULID, error) {
	if in.Module != nil {
		return in.Module.Space, nil
	}
	settings, err := s.d.Stacks.Settings(ctx, in.Account, in.Stack)
	if err != nil {
		return kernel.ULID{}, err //nolint:wrapcheck // the stacks domain names the read
	}
	return settings.Space, nil
}

// DriftDisabledNote is the note of a drift detection run failed as it is
// created, on a pool whose drift detection run limit is 0.
const DriftDisabledNote = "The worker pool disables drift detection: its drift detection run limit is 0, so it runs no drift detection run."

// driftDisabled fails run, a drift detection run just created QUEUED, in
// the creating transaction when its pool's drift detection run limit is
// 0, which no claim ever passes: the run is kept as a record of the
// detection the pool refused, rather than waiting for ever. A null or
// negative limit sets none.
//
// ref: decision 0008 § "Claiming runs"
func (s *Service) driftDisabled(ctx context.Context, run lifecycle.Run) error {
	if run.WorkerPool == nil || s.d.Pools == nil {
		return nil
	}
	pool, err := s.d.Pools.PoolMetadata(ctx, run.Account, *run.WorkerPool)
	if err != nil {
		return fmt.Errorf("runs: read the pool of drift detection run %s: %w", run.ID, err)
	}
	if pool.DriftLimit == nil || *pool.DriftLimit != 0 {
		return nil
	}
	_, err = s.d.Lifecycle.Transition(ctx, lifecycle.Request{
		Account: run.Account, Run: run.ID, Version: run.Version, To: kernel.RunStateFailed,
		Driver: machine.DriverScheduler, Note: DriftDisabledNote,
	})
	return err //nolint:wrapcheck // the lifecycle names the move
}

// creationShape reports whether in's task and runtime configuration fit its
// type: a task exactly on a TASK run, with a command kernel.Task.Check
// accepts; a runtime configuration, a JSON object, and its variables only
// on a TRACKED run, and the configuration without variables on a module's
// run, whose configuration elements are its environment; drift detection only on a PROPOSED run; and each of
// these only with Mode None, since each always creates a fresh run; a skip
// note only on a module's test run. Each
// external dependency ID must be one external.ValidID accepts.
func creationShape(in runsapi.CreateRequest) bool {
	if in.SkipNote != "" && (in.Module == nil || in.Type != kernel.RunTypeTesting) {
		return false
	}
	if (in.Type == kernel.RunTypeTask) != (in.Task != nil) {
		return false
	}
	for _, id := range in.ExternalDependencies {
		if !external.ValidID(id) {
			return false
		}
	}
	if in.DriftDetection && (in.Type != kernel.RunTypeProposed || in.Mode != runsapi.None) {
		return false
	}
	if in.Task != nil && (in.Task.Check("/command") != nil || in.Mode != runsapi.None) {
		return false
	}
	if in.RuntimeConfig == nil {
		return len(in.Environment) == 0
	}
	var object map[string]json.RawMessage
	if in.Module != nil && len(in.Environment) != 0 {
		return false
	}
	return (in.Type == kernel.RunTypeTracked || in.Module != nil) && in.Mode == runsapi.None &&
		json.Unmarshal(in.RuntimeConfig, &object) == nil && object != nil
}

func creationReceipts(in []runsapi.PolicyReceipt) ([]policyapi.Receipt, error) {
	out := make([]policyapi.Receipt, 0, len(in))
	for _, r := range in {
		if r.ID.IsZero() || r.Policy.IsZero() || r.PolicyVersion < 1 || r.PolicyName == "" || r.CreatedAt.IsZero() ||
			r.Type != string(policyapi.Push) || (r.Engine != "REGO_V0" && r.Engine != "REGO_V1") ||
			(r.Outcome != string(policyapi.PushRun) && r.Outcome != string(policyapi.Ignore)) || !json.Valid(r.Decision) {
			return nil, runsapi.ErrCreationInput
		}
		var failure *policyapi.Failure
		if r.Failure != nil {
			if r.Failure.Code == "" || r.Failure.Message == "" {
				return nil, runsapi.ErrCreationInput
			}
			failure = &policyapi.Failure{Code: r.Failure.Code, Message: r.Failure.Message}
		}
		out = append(out, policyapi.Receipt{
			ID: r.ID, Policy: r.Policy, PolicyName: r.PolicyName, PolicyVersion: r.PolicyVersion,
			Type: policyapi.Type(r.Type), Engine: r.Engine, Outcome: policyapi.Outcome(r.Outcome), Decision: bytes.Clone(r.Decision),
			Flags: slices.Clone(r.Flags), ResetFlags: slices.Clone(r.ResetFlags), Sample: r.Sample, Failure: failure, CreatedAt: r.CreatedAt,
		})
	}
	return out, nil
}
