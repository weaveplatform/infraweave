package http

import (
	"context"
	"errors"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/control"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/trigger"
)

// Actions are the operations RunTrigger, RunConfirm and RunDiscard for a
// domain that has decided them itself.
type Actions struct {
	trigger *trigger.Service
	control *control.Service
}

// NewActions returns the actions over the services the operations call.
func NewActions(t *trigger.Service, c *control.Service) Actions {
	return Actions{trigger: t, control: c}
}

var _ runsapi.Actions = Actions{}

// Trigger is RunTrigger without a body.
func (a Actions) Trigger(ctx context.Context, p kernel.Principal, slug string) (kernel.ULID, error) {
	v, err := a.trigger.Trigger(ctx, p, slug, trigger.Input{})
	return v.Run.ID, refusal(err, slug, "")
}

// Confirm is RunConfirm of run.
func (a Actions) Confirm(ctx context.Context, p kernel.Principal, slug string, run kernel.ULID) error {
	_, err := a.control.Confirm(ctx, p, slug, run.String(), "")
	return refusal(err, slug, run.String())
}

// Discard is RunDiscard of run.
func (a Actions) Discard(ctx context.Context, p kernel.Principal, slug string, run kernel.ULID) error {
	_, err := a.control.Discard(ctx, p, slug, run.String(), "")
	return refusal(err, slug, run.String())
}

// refusal is err as an *runsapi.ActionRefused where the operation answers a
// problem, and err itself where it fails.
func refusal(err error, slug, run string) error {
	if err == nil {
		return nil
	}
	p, ok := errors.AsType[*problem.Error](runError(err, slug, run))
	if !ok {
		return err
	}
	r, held := errors.AsType[*control.Refused](err)
	return &runsapi.ActionRefused{Detail: p.Problem.Detail, Keep: held && r.Needs == read.ConfirmNeedsApproval}
}
