package scheduleshttp

import (
	"context"
	"errors"
	"fmt"
	"slices"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/strict"
	"github.com/weaveplatform/infraweave/internal/schedules/core/schedule"
)

// StackIntegrationDriftDetectionCreate creates a stack's drift detection
// configuration.
func (s Server) StackIntegrationDriftDetectionCreate(
	ctx context.Context,
	req api.StackIntegrationDriftDetectionCreateRequestObject,
) (api.StackIntegrationDriftDetectionCreateResponseObject, error) {
	v, _, err := s.detection(ctx, false, func(p kernel.Principal) (schedule.Detection, error) {
		return s.svc.CreateDetection(ctx, p, accessapi.ClientAddr(ctx), req.StackId, ofDetection(*req.Body))
	})
	if err != nil {
		return nil, err
	}
	return api.StackIntegrationDriftDetectionCreate200JSONResponse{Body: v}, nil
}

// StackIntegrationDriftDetectionUpdate replaces a stack's drift detection
// configuration with its body.
func (s Server) StackIntegrationDriftDetectionUpdate(
	ctx context.Context,
	req api.StackIntegrationDriftDetectionUpdateRequestObject,
) (api.StackIntegrationDriftDetectionUpdateResponseObject, error) {
	v, d, err := s.detection(ctx, false, func(p kernel.Principal) (schedule.Detection, error) {
		return s.svc.UpdateDetection(ctx, p, accessapi.ClientAddr(ctx), req.StackId,
			strict.IfMatch(req.Params.IfMatch), ofDetection(*req.Body))
	})
	if err != nil {
		return nil, err
	}
	return api.StackIntegrationDriftDetectionUpdate200JSONResponse{
		Body: v, Headers: api.StackIntegrationDriftDetectionUpdate200ResponseHeaders{ETag: detectionETag(d)},
	}, nil
}

// StackIntegrationDriftDetectionPatch changes the members of a stack's
// drift detection configuration its merge patch names and keeps the rest,
// writing the result as StackIntegrationDriftDetectionUpdate writes its
// body.
func (s Server) StackIntegrationDriftDetectionPatch(
	ctx context.Context,
	req api.StackIntegrationDriftDetectionPatchRequestObject,
) (api.StackIntegrationDriftDetectionPatchResponseObject, error) {
	v, d, err := s.detection(ctx, false, func(p kernel.Principal) (schedule.Detection, error) {
		read := func() (api.DriftDetectionIntegrationInput, int64, error) {
			d, err := s.svc.Detection(ctx, p, req.StackId)
			if err != nil {
				return api.DriftDetectionIntegrationInput{}, 0, err //nolint:wrapcheck // answered by scheduleError
			}
			return detectionInput(d), d.Version, nil
		}
		write := func(body api.DriftDetectionIntegrationInput, expect kernel.Expect) (schedule.Detection, error) {
			//nolint:wrapcheck // answered by scheduleError
			return s.svc.UpdateDetection(ctx, p, accessapi.ClientAddr(ctx), req.StackId, expect,
				ofDetection(body))
		}
		//nolint:wrapcheck // as above
		return strict.Apply(strict.IfMatch(req.Params.IfMatch), patchOf(req.Body), read, write)
	})
	if err != nil {
		return nil, err
	}
	return api.StackIntegrationDriftDetectionPatch200JSONResponse{
		Body: v, Headers: api.StackIntegrationDriftDetectionPatch200ResponseHeaders{ETag: detectionETag(d)},
	}, nil
}

// StackIntegrationDriftDetectionDelete deletes a stack's drift detection
// configuration and answers it as it was, marked deleted.
func (s Server) StackIntegrationDriftDetectionDelete(
	ctx context.Context,
	req api.StackIntegrationDriftDetectionDeleteRequestObject,
) (api.StackIntegrationDriftDetectionDeleteResponseObject, error) {
	v, _, err := s.detection(ctx, true, func(p kernel.Principal) (schedule.Detection, error) {
		return s.svc.DeleteDetection(ctx, p, accessapi.ClientAddr(ctx), req.StackId,
			strict.IfMatch(req.Params.IfMatch))
	})
	if err != nil {
		return nil, err
	}
	return api.StackIntegrationDriftDetectionDelete200JSONResponse{Body: v}, nil
}

// detection runs op as the request's principal and answers its
// configuration as the API shows it, marked deleted when deleted is set.
func (s Server) detection(ctx context.Context, deleted bool, op func(kernel.Principal) (schedule.Detection, error)) (api.DriftDetectionIntegration, schedule.Detection, error) {
	p, ok := kernel.PrincipalFrom(ctx)
	if !ok {
		//nolint:wrapcheck // a problem, answered as it is
		return api.DriftDetectionIntegration{}, schedule.Detection{}, problem.Unauthenticated.Error(
			"The request carries no valid credential.")
	}
	d, err := op(p)
	if err != nil {
		return api.DriftDetectionIntegration{}, schedule.Detection{}, detectionError(err)
	}
	view, err := s.svc.DetectionView(ctx, d)
	if err != nil {
		return api.DriftDetectionIntegration{}, schedule.Detection{}, err //nolint:wrapcheck // the service names it
	}
	v := api.DriftDetectionIntegration{
		Schedule: slices.Clone(view.Cron), Timezone: view.Timezone, Reconcile: view.Reconcile,
		IgnoreState: view.IgnoreState, Deleted: deleted,
	}
	if view.NextFire != nil && !deleted {
		v.NextSchedule = new(int32(view.NextFire.Unix())) //nolint:gosec // the API's int32 holds seconds until 2038
	}
	return v, d, nil
}

// detectionError answers the service's refusals, an *schedule.Exists as 409
// already-exists and the rest as scheduleError does.
func detectionError(err error) error {
	if e, ok := errors.AsType[*schedule.Exists](err); ok {
		//nolint:wrapcheck // a problem, answered as it is
		return problem.AlreadyExists.Error(fmt.Sprintf(
			"Stack %q already has a drift detection configuration; replace it instead.", e.Stack))
	}
	return scheduleError(err)
}

// detectionETag is d's entity tag.
func detectionETag(d schedule.Detection) *string { return new(strict.ETag(d.Version)) }

// detectionInput is d as its input names it.
func detectionInput(d schedule.Detection) api.DriftDetectionIntegrationInput {
	return api.DriftDetectionIntegrationInput{
		Schedule: slices.Clone(d.Cron), Timezone: new(d.Timezone), Reconcile: d.Reconcile,
		IgnoreState: new(d.IgnoreState),
	}
}

// ofDetection is a drift detection configuration's input as the service
// takes it; an ignoreState the input leaves out or nulls is false.
func ofDetection(in api.DriftDetectionIntegrationInput) schedule.DetectionInput {
	return schedule.DetectionInput{
		Cron: in.Schedule, Timezone: in.Timezone, Reconcile: in.Reconcile,
		IgnoreState: in.IgnoreState != nil && *in.IgnoreState,
	}
}
