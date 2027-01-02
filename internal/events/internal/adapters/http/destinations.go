package http

import (
	"context"
	"errors"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/destinations"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/strict"
)

// Destinations is what the operations on audit trail destinations call;
// *destinations.Service is one.
type Destinations interface {
	List(ctx context.Context, account kernel.AccountID) ([]destinations.Destination, error)
	Create(ctx context.Context, p kernel.Principal, in destinations.Input) (destinations.Destination, error)
	Update(ctx context.Context, p kernel.Principal, id kernel.ULID, expect kernel.Expect, u destinations.Update) (destinations.Destination, error)
	Pause(ctx context.Context, p kernel.Principal, id kernel.ULID) (destinations.Destination, error)
	Resume(ctx context.Context, p kernel.Principal, id kernel.ULID) (destinations.Destination, error)
	Delete(ctx context.Context, p kernel.Principal, id kernel.ULID, expect kernel.Expect) error
	Test(ctx context.Context, p kernel.Principal, id kernel.ULID) (*destinations.Failure, error)
}

// AuditTrailDestinations lists the account's audit trail destinations.
func (s Server) AuditTrailDestinations(ctx context.Context, _ api.AuditTrailDestinationsRequestObject) (api.AuditTrailDestinationsResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	found, err := s.destinations.List(ctx, p.AccountID)
	if err != nil {
		return nil, destinationError(err)
	}
	out := make([]api.AuditTrailDestination, 0, len(found))
	for _, d := range found {
		out = append(out, destinationView(d))
	}
	return api.AuditTrailDestinations200JSONResponse{Body: out}, nil
}

// AuditTrailDestinationCreate creates a destination whose endpoint takes a
// test event.
func (s Server) AuditTrailDestinationCreate(ctx context.Context, req api.AuditTrailDestinationCreateRequestObject) (api.AuditTrailDestinationCreateResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	d, err := s.destinations.Create(ctx, p, destinations.Input{Endpoint: req.Body.Endpoint, Headers: headersOf(req.Body.Headers), BatchSize: req.Body.BatchSize})
	if err != nil {
		return nil, destinationError(err)
	}
	return api.AuditTrailDestinationCreate201JSONResponse{Body: destinationView(d)}, nil
}

// AuditTrailDestinationUpdate changes the settings the caller names.
func (s Server) AuditTrailDestinationUpdate(ctx context.Context, req api.AuditTrailDestinationUpdateRequestObject) (api.AuditTrailDestinationUpdateResponseObject, error) {
	d, err := s.updateDestination(ctx, req.AuditTrailDestinationId, req.Params.IfMatch, *req.Body)
	if err != nil {
		return nil, err
	}
	return api.AuditTrailDestinationUpdate200JSONResponse{
		Body: destinationView(d), Headers: api.AuditTrailDestinationUpdate200ResponseHeaders{ETag: destinationETag(d)},
	}, nil
}

// AuditTrailDestinationPatch changes the settings its merge patch names. The
// update keeps what it isn't given, so the patch is applied to an empty one.
func (s Server) AuditTrailDestinationPatch(ctx context.Context, req api.AuditTrailDestinationPatchRequestObject) (api.AuditTrailDestinationPatchResponseObject, error) {
	var patch map[string]any
	if req.Body != nil {
		patch = *req.Body
	}
	body, err := strict.Patch(api.AuditTrailDestinationUpdateInput{}, patch)
	if err != nil {
		return nil, destinationError(err)
	}
	d, err := s.updateDestination(ctx, req.AuditTrailDestinationId, req.Params.IfMatch, body)
	if err != nil {
		return nil, err
	}
	return api.AuditTrailDestinationPatch200JSONResponse{
		Body: destinationView(d), Headers: api.AuditTrailDestinationPatch200ResponseHeaders{ETag: destinationETag(d)},
	}, nil
}

func (s Server) updateDestination(ctx context.Context, raw string, match *string, body api.AuditTrailDestinationUpdateInput) (destinations.Destination, error) {
	p, id, err := destination(ctx, raw)
	if err != nil {
		return destinations.Destination{}, err
	}
	u := destinations.Update{Endpoint: body.Endpoint, BatchSize: body.BatchSize, Set: headersOf(body.SetHeaders)}
	if body.RemoveHeaderNames != nil {
		u.Remove = *body.RemoveHeaderNames
	}
	d, err := s.destinations.Update(ctx, p, id, strict.IfMatch(match), u)
	if err != nil {
		return destinations.Destination{}, destinationError(err)
	}
	return d, nil
}

func destinationETag(d destinations.Destination) *string {
	tag := strict.ETag(d.Version)
	return &tag
}

// AuditTrailDestinationPause pauses a destination.
func (s Server) AuditTrailDestinationPause(ctx context.Context, req api.AuditTrailDestinationPauseRequestObject) (api.AuditTrailDestinationPauseResponseObject, error) {
	p, id, err := destination(ctx, req.AuditTrailDestinationId)
	if err != nil {
		return nil, err
	}
	d, err := s.destinations.Pause(ctx, p, id)
	if err != nil {
		return nil, destinationError(err)
	}
	return api.AuditTrailDestinationPause200JSONResponse{Body: destinationView(d)}, nil
}

// AuditTrailDestinationResume resumes a destination.
func (s Server) AuditTrailDestinationResume(ctx context.Context, req api.AuditTrailDestinationResumeRequestObject) (api.AuditTrailDestinationResumeResponseObject, error) {
	p, id, err := destination(ctx, req.AuditTrailDestinationId)
	if err != nil {
		return nil, err
	}
	d, err := s.destinations.Resume(ctx, p, id)
	if err != nil {
		return nil, destinationError(err)
	}
	return api.AuditTrailDestinationResume200JSONResponse{Body: destinationView(d)}, nil
}

// AuditTrailDestinationDelete deletes a destination and answers its ID.
func (s Server) AuditTrailDestinationDelete(ctx context.Context, req api.AuditTrailDestinationDeleteRequestObject) (api.AuditTrailDestinationDeleteResponseObject, error) {
	p, id, err := destination(ctx, req.AuditTrailDestinationId)
	if err != nil {
		return nil, err
	}
	if err := s.destinations.Delete(ctx, p, id, strict.IfMatch(req.Params.IfMatch)); err != nil {
		return nil, destinationError(err)
	}
	return api.AuditTrailDestinationDelete200JSONResponse{Body: id.String()}, nil
}

// AuditTrailDestinationTest sends a test event to a destination.
func (s Server) AuditTrailDestinationTest(ctx context.Context, req api.AuditTrailDestinationTestRequestObject) (api.AuditTrailDestinationTestResponseObject, error) {
	p, id, err := destination(ctx, req.AuditTrailDestinationId)
	if err != nil {
		return nil, err
	}
	failed, err := s.destinations.Test(ctx, p, id)
	if err != nil {
		return nil, destinationError(err)
	}
	return api.AuditTrailDestinationTest200JSONResponse{Body: api.AuditTrailDestinationTestResult{Error: deliveryErrorView(failed)}}, nil
}

// destination is the caller and the destination its path names.
func destination(ctx context.Context, named string) (kernel.Principal, kernel.ULID, error) {
	p, err := principal(ctx)
	if err != nil {
		return p, kernel.ULID{}, err
	}
	id, err := kernel.ParseULID(named)
	if err != nil {
		return p, id, destinationError(destinations.ErrNotFound)
	}
	return p, id, nil
}

func destinationView(d destinations.Destination) api.AuditTrailDestination {
	out := api.AuditTrailDestination{
		Id: d.ID.String(), Endpoint: d.Endpoint, HeaderNames: append([]string{}, d.HeaderNames...), BatchSize: int32(d.BatchSize), //nolint:gosec // at most 1000
		Protocol: api.OTLPHTTP, State: api.AuditTrailDestinationStateACTIVE, CreatedAt: unix(d.CreatedAt), StateChangedAt: unix(d.StateChangedAt),
		PauseError: deliveryErrorView(d.PauseError),
	}
	if d.Paused != "" {
		why := api.AuditTrailDestinationPauseReason(d.Paused)
		out.State, out.PauseReason = api.AuditTrailDestinationStatePAUSED, &why
	}
	if d.DeliveredAt != nil {
		at := unix(*d.DeliveredAt)
		out.LastDeliveredAt = &at
	}
	return out
}

func deliveryErrorView(f *destinations.Failure) *api.AuditTrailDestinationDeliveryError {
	if f == nil {
		return nil
	}
	out := api.AuditTrailDestinationDeliveryError{Message: f.Message, OccurredAt: unix(f.At)}
	if f.Status != 0 {
		status := int32(f.Status) //nolint:gosec // an HTTP status
		out.HttpStatus = &status
	}
	return &out
}

func destinationError(err error) error {
	switch {
	case errors.Is(err, destinations.ErrNotFound):
		return problem.NotFound.Error("No such audit trail destination in this account.") //nolint:wrapcheck // the answer itself
	case errors.Is(err, destinations.ErrChanged):
		return problem.InvalidState.Error("Nothing was saved: the destination changed meanwhile.") //nolint:wrapcheck // as above
	}
	return webhookError(err)
}
