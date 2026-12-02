package report

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/weaveplatform/infraweave/internal/iac/plan"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// driftFinished acts on run, a drift detection run the plan decision
// finished, in the decision's transaction: it reads the drift its plan
// found, marks the stack and those resources drifted, or clears the
// stack's marks when the plan found none, appends drift_detected when
// there is any, and hands the drift to each bound runsapi.DriftHook,
// which a run without drift reaches too. run is the run as it was in
// PLANNING, whose plan's JSON the drift is read from. A run whose plan
// could not be read leaves the stack's marks as they are, since it
// learned nothing about them.
//
// ref: decision 0015 § "One event model"
// ref: decision 0008 § "Phases, reports and the plan decision"
func (s *Service) driftFinished(ctx context.Context, run lifecycle.Run) error {
	drifted, read, err := s.drifted(ctx, run)
	if err != nil {
		return err
	}
	if read {
		addresses := make([]string, 0, len(drifted))
		for _, r := range drifted {
			addresses = append(addresses, r.Address)
		}
		if err := s.d.Store.ReplaceDrift(ctx, run, addresses, s.d.Now().UTC()); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
	}
	if len(drifted) > 0 {
		if err := s.driftDetected(ctx, run, drifted); err != nil {
			return err
		}
	}
	d := runsapi.Drift{
		Account: run.Account, Run: run.ID, Stack: run.Stack, Commit: run.Commit.Hash,
		Addresses: make([]string, 0, len(drifted)),
	}
	for _, r := range drifted {
		d.Addresses = append(d.Addresses, r.Address)
	}
	s.mu.RLock()
	hooks := s.hooks
	s.mu.RUnlock()
	for _, h := range hooks {
		if err := h.Finished(ctx, d); err != nil {
			return fmt.Errorf("runs: finish drift detection run %s: %w", run.ID, err)
		}
	}
	return nil
}

// drifted reads the resources the plan's JSON run recorded while
// planning found changed outside the tool, and whether it read that
// plan. A run that recorded no plan JSON at that version, or one this
// server cannot read as a single plan, such as a Terragrunt units plan,
// found none and read no plan: the run has no plan to repair from, and
// failing its finish would only repeat the report.
func (s *Service) drifted(ctx context.Context, run lifecycle.Run) ([]plan.Drifted, bool, error) {
	ok, err := s.d.Store.Recorded(ctx, run, run.Version, workersapi.UploadArtifact, PlanDocument)
	if err != nil || !ok {
		return nil, false, err //nolint:wrapcheck // the store names the read
	}
	var p plan.Plan
	err = s.read(ctx, key(run, PlanDocument), func(r io.Reader) (err error) {
		p, err = plan.Parse(r)
		return err //nolint:wrapcheck // plan names the document
	})
	switch {
	case errors.Is(err, plan.ErrMalformed), errors.Is(err, plan.ErrFormat),
		errors.Is(err, plan.ErrTooLarge), errors.Is(err, objectstore.ErrNotFound):
		return nil, false, nil
	case err != nil:
		return nil, false, fmt.Errorf("runs: read the drift of run %s: %w", run.ID, err)
	}
	return p.Drift, true, nil
}

// repaired clears, in the report's transaction, the drift marks of the
// addresses run's apply changed: those its plan's JSON, recorded while
// planning, lists with a change other than a no-op or a read, a moved
// resource under both its addresses. A mark the apply did not touch
// stays until the stack's next drift detection run replaces the set. A
// run whose plan retention removed, or one this server cannot read as a
// single plan, clears none, since what it changed is not known.
func (s *Service) repaired(ctx context.Context, run lifecycle.Run) error {
	planned, ok, err := s.d.Store.Planned(ctx, run, PlanDocument)
	if err != nil || !ok {
		return err //nolint:wrapcheck // the store names the read
	}
	var p plan.Plan
	err = s.read(ctx, planned, func(r io.Reader) (err error) {
		p, err = plan.Parse(r)
		return err //nolint:wrapcheck // plan names the document
	})
	switch {
	case errors.Is(err, plan.ErrMalformed), errors.Is(err, plan.ErrFormat),
		errors.Is(err, plan.ErrTooLarge), errors.Is(err, objectstore.ErrNotFound):
		return nil
	case err != nil:
		return fmt.Errorf("runs: read what run %s's apply changed: %w", run.ID, err)
	}
	var addresses []string
	for _, c := range p.Changes {
		if (c.Metadata.Type == plan.TypeNoop && !c.Metadata.Moved) || c.Metadata.Type == plan.TypeRead {
			continue
		}
		addresses = append(addresses, c.Address)
		if c.PreviousAddress != nil {
			addresses = append(addresses, *c.PreviousAddress)
		}
	}
	if len(addresses) == 0 {
		return nil
	}
	return s.d.Store.ClearDrifted(ctx, run, addresses) //nolint:wrapcheck // the store names the write
}

// errNoOutbox refuses a drift_detected event when the service was built
// without an outbox, which would otherwise lose the event in silence.
var errNoOutbox = errors.New("runs: no outbox bound")

// driftDetected appends run's drift_detected event, its subject the
// run's stack, with each drifted resource.
func (s *Service) driftDetected(ctx context.Context, run lifecycle.Run, drifted []plan.Drifted) error {
	if s.d.Events == nil {
		return fmt.Errorf("%w: drift_detected of run %s", errNoOutbox, run.ID)
	}
	st, err := s.d.Stacks.Get(ctx, run.Account, run.Stack)
	if err != nil {
		return err //nolint:wrapcheck // the stacks domain names the read
	}
	doc := runsapi.DriftDetected{
		Run:       runsapi.DriftRun{ID: run.ID, Commit: run.Commit.Hash},
		Stack:     runsapi.UpdatedStack{ID: st.Slug, ULID: st.ID, Name: st.Name},
		Resources: make([]runsapi.DriftResource, 0, len(drifted)),
	}
	if run.TriggeredBy != "" {
		doc.Run.TriggeredBy = &run.TriggeredBy
	}
	for _, r := range drifted {
		actions := r.Actions
		if actions == nil {
			actions = []string{}
		}
		doc.Resources = append(doc.Resources, runsapi.DriftResource{
			Address: r.Address, Mode: r.Mode, Type: r.Type, Name: r.Name, Provider: r.Provider,
			Actions: actions,
		})
	}
	body, err := json.Marshal(doc)
	if err != nil {
		return fmt.Errorf("runs: encode the drift_detected of run %s: %w", run.ID, err)
	}
	at := s.d.Now().UTC()
	_, err = s.d.Events.Append(ctx, outbox.Event{
		Account:       run.Account.ULID,
		Kind:          runsapi.DriftDetectedKind,
		SchemaVersion: runsapi.DriftDetectedVersion,
		Space:         st.Space.String(),
		Subject:       outbox.Subject{Kind: "stack", ID: st.ID.String()},
		// The stack has no counter of its detections, and the run's state
		// version orders only the run's own events, so the finish time
		// orders the stack's drift_detected events.
		Sequence:   at.UnixNano(),
		OccurredAt: at,
		Document:   body,
	})
	return err //nolint:wrapcheck // the outbox names the append
}
