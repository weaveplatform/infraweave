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
// finished, in the decision's transaction: it reads the plan the run
// recorded, makes the addresses that plan would change the stack's
// drifted resources, or clears the stack's marks when it would change
// none, appends drift_detected when the plan's refresh found resources
// changed outside the tool, and hands those to each bound
// runsapi.DriftHook, which a run without any reaches too. run is the run
// as it was in PLANNING, whose plan's JSON is read. A run whose plan
// could not be read leaves the stack's marks as they are, since it
// learned nothing about them.
//
// ref: decision 0015 § "One event model"
// ref: decision 0008 § "Phases, reports and the plan decision"
func (s *Service) driftFinished(ctx context.Context, run lifecycle.Run) error {
	p, read, err := s.planned(ctx, run)
	if err != nil {
		return err
	}
	if read {
		err := s.d.Store.ReplaceDrift(ctx, run, changed(p), s.d.Now().UTC())
		if err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
	}
	if p.DriftFound() {
		if err := s.driftDetected(ctx, run, p.Drift); err != nil {
			return err
		}
	}
	d := runsapi.Drift{
		Account: run.Account, Run: run.ID, Stack: run.Stack, Commit: run.Commit.Hash,
		Addresses: make([]string, 0, len(p.Drift)),
	}
	for _, r := range p.Drift {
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

// changed are the addresses p would change, which a drift detection run
// marks drifted: each of its changes but a no-op or a read, whether the
// resource was changed outside the tool or its code changed, since the
// run asks only whether the stack still matches its code.
func changed(p plan.Plan) []string {
	var addresses []string
	for _, c := range p.Changes {
		if c.Metadata.Type != plan.TypeNoop && c.Metadata.Type != plan.TypeRead {
			addresses = append(addresses, c.Address)
		}
	}
	return addresses
}

// planned reads the plan's JSON run recorded while planning, and whether
// it read one. A run that recorded no plan JSON at that version, or one
// this server cannot read as a single plan, such as a Terragrunt units
// plan, read none: the run has no plan to repair from, and failing its
// finish would only repeat the report.
func (s *Service) planned(ctx context.Context, run lifecycle.Run) (plan.Plan, bool, error) {
	ok, err := s.d.Store.Recorded(ctx, run, run.Version, workersapi.UploadArtifact, PlanDocument)
	if err != nil || !ok {
		return plan.Plan{}, false, err //nolint:wrapcheck // the store names the read
	}
	var p plan.Plan
	err = s.read(ctx, key(run, PlanDocument), func(r io.Reader) (err error) {
		p, err = plan.Parse(r)
		return err //nolint:wrapcheck // plan names the document
	})
	switch {
	case errors.Is(err, plan.ErrMalformed), errors.Is(err, plan.ErrFormat),
		errors.Is(err, plan.ErrTooLarge), errors.Is(err, objectstore.ErrNotFound):
		return plan.Plan{}, false, nil
	case err != nil:
		return plan.Plan{}, false, fmt.Errorf("runs: read the plan of drift detection run %s: %w",
			run.ID, err)
	}
	return p, true, nil
}

// undrifted clears, in the report's transaction, every drift mark of
// run's stack and its detecting run: run is a tracked run that finished,
// whose stack then matches its code, or a destroy run that left it no
// resources.
func (s *Service) undrifted(ctx context.Context, run lifecycle.Run) error {
	//nolint:wrapcheck // the store names the write
	return s.d.Store.ReplaceDrift(ctx, run, nil, s.d.Now().UTC())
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
