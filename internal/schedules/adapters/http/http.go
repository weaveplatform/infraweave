package scheduleshttp

import (
	"context"
	"errors"
	"fmt"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/strict"
	"github.com/weaveplatform/infraweave/internal/schedules/core/schedule"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// Server is the schedules domain's partial of the API's strict server.
// The route table has decided each operation's action on the stack's
// space before its handler runs, gated it on the scheduling feature, and
// answered 404 for a stack the caller cannot read.
type Server struct{ svc *schedule.Service }

// New returns the partial over the service.
func New(svc *schedule.Service) Server { return Server{svc: svc} }

// StackScheduledRun answers one of a stack's scheduled runs.
func (s Server) StackScheduledRun(ctx context.Context, req api.StackScheduledRunRequestObject) (api.StackScheduledRunResponseObject, error) {
	v, _, err := s.run(ctx, func(p kernel.Principal) (schedule.Schedule, error) {
		return s.svc.Get(ctx, p, req.StackId, schedule.Run, req.Params.Id)
	})
	if err != nil {
		return nil, err
	}
	return api.StackScheduledRun200JSONResponse{Body: v}, nil
}

// StackScheduledRunCreate creates a scheduled run on a stack.
func (s Server) StackScheduledRunCreate(ctx context.Context, req api.StackScheduledRunCreateRequestObject) (api.StackScheduledRunCreateResponseObject, error) {
	in, err := ofRun(*req.Body)
	if err != nil {
		return nil, err
	}
	v, _, err := s.run(ctx, func(p kernel.Principal) (schedule.Schedule, error) {
		return s.svc.Create(ctx, p, accessapi.ClientAddr(ctx), req.StackId, schedule.Run, in)
	})
	if err != nil {
		return nil, err
	}
	return api.StackScheduledRunCreate201JSONResponse{Body: v}, nil
}

// StackScheduledRunUpdate replaces a stack's scheduled run with its body.
func (s Server) StackScheduledRunUpdate(ctx context.Context, req api.StackScheduledRunUpdateRequestObject) (api.StackScheduledRunUpdateResponseObject, error) {
	in, err := ofRun(*req.Body)
	if err != nil {
		return nil, err
	}
	v, sc, err := s.run(ctx, func(p kernel.Principal) (schedule.Schedule, error) {
		return s.svc.Update(ctx, p, accessapi.ClientAddr(ctx), req.StackId, schedule.Run,
			req.ScheduledRunId, strict.IfMatch(req.Params.IfMatch), in)
	})
	if err != nil {
		return nil, err
	}
	return api.StackScheduledRunUpdate200JSONResponse{
		Body: v, Headers: api.StackScheduledRunUpdate200ResponseHeaders{ETag: etag(sc)},
	}, nil
}

// StackScheduledRunPatch changes the members of a stack's scheduled run
// its merge patch names and keeps the rest, writing the result as
// StackScheduledRunUpdate writes its body. A patch that does not name
// runtimeConfig keeps the run's, whose variables' values no read answers.
func (s Server) StackScheduledRunPatch(ctx context.Context, req api.StackScheduledRunPatchRequestObject) (api.StackScheduledRunPatchResponseObject, error) {
	patch := patchOf(req.Body)
	_, named := patch["runtimeConfig"]
	v, sc, err := s.run(ctx, func(p kernel.Principal) (schedule.Schedule, error) {
		return apply(ctx, s.svc, p, req.StackId, schedule.Run, req.ScheduledRunId, req.Params.IfMatch,
			patch, runInput, func(body api.ScheduledRunInput) (schedule.Input, error) {
				in, err := ofRun(body)
				in.KeepRuntimeConfig = !named
				return in, err
			})
	})
	if err != nil {
		return nil, err
	}
	return api.StackScheduledRunPatch200JSONResponse{
		Body: v, Headers: api.StackScheduledRunPatch200ResponseHeaders{ETag: etag(sc)},
	}, nil
}

// StackScheduledRunDelete deletes a stack's scheduled run and answers it
// as it was.
func (s Server) StackScheduledRunDelete(ctx context.Context, req api.StackScheduledRunDeleteRequestObject) (api.StackScheduledRunDeleteResponseObject, error) {
	v, _, err := s.run(ctx, func(p kernel.Principal) (schedule.Schedule, error) {
		return s.svc.Delete(ctx, p, accessapi.ClientAddr(ctx), req.StackId, schedule.Run,
			req.ScheduledRunId, strict.IfMatch(req.Params.IfMatch))
	})
	if err != nil {
		return nil, err
	}
	return api.StackScheduledRunDelete200JSONResponse{Body: v}, nil
}

// StackScheduledTask answers one of a stack's scheduled tasks.
func (s Server) StackScheduledTask(ctx context.Context, req api.StackScheduledTaskRequestObject) (api.StackScheduledTaskResponseObject, error) {
	v, _, err := s.task(ctx, req.StackId, func(p kernel.Principal) (schedule.Schedule, error) {
		return s.svc.Get(ctx, p, req.StackId, schedule.Task, req.Params.Id)
	})
	if err != nil {
		return nil, err
	}
	return api.StackScheduledTask200JSONResponse{Body: v}, nil
}

// StackScheduledTaskCreate creates a scheduled task on a stack.
func (s Server) StackScheduledTaskCreate(ctx context.Context, req api.StackScheduledTaskCreateRequestObject) (api.StackScheduledTaskCreateResponseObject, error) {
	v, _, err := s.task(ctx, req.StackId, func(p kernel.Principal) (schedule.Schedule, error) {
		return s.svc.Create(ctx, p, accessapi.ClientAddr(ctx), req.StackId, schedule.Task, ofTask(*req.Body))
	})
	if err != nil {
		return nil, err
	}
	return api.StackScheduledTaskCreate201JSONResponse{Body: v}, nil
}

// StackScheduledTaskUpdate replaces a stack's scheduled task with its
// body.
func (s Server) StackScheduledTaskUpdate(ctx context.Context, req api.StackScheduledTaskUpdateRequestObject) (api.StackScheduledTaskUpdateResponseObject, error) {
	v, sc, err := s.task(ctx, req.StackId, func(p kernel.Principal) (schedule.Schedule, error) {
		return s.svc.Update(ctx, p, accessapi.ClientAddr(ctx), req.StackId, schedule.Task,
			req.ScheduledTaskId, strict.IfMatch(req.Params.IfMatch), ofTask(*req.Body))
	})
	if err != nil {
		return nil, err
	}
	return api.StackScheduledTaskUpdate200JSONResponse{
		Body: v, Headers: api.StackScheduledTaskUpdate200ResponseHeaders{ETag: etag(sc)},
	}, nil
}

// StackScheduledTaskPatch changes the members of a stack's scheduled task
// its merge patch names and keeps the rest, writing the result as
// StackScheduledTaskUpdate writes its body.
func (s Server) StackScheduledTaskPatch(ctx context.Context, req api.StackScheduledTaskPatchRequestObject) (api.StackScheduledTaskPatchResponseObject, error) {
	v, sc, err := s.task(ctx, req.StackId, func(p kernel.Principal) (schedule.Schedule, error) {
		return apply(ctx, s.svc, p, req.StackId, schedule.Task, req.ScheduledTaskId, req.Params.IfMatch,
			patchOf(req.Body), taskInput, func(body api.ScheduledTaskInput) (schedule.Input, error) {
				return ofTask(body), nil
			})
	})
	if err != nil {
		return nil, err
	}
	return api.StackScheduledTaskPatch200JSONResponse{
		Body: v, Headers: api.StackScheduledTaskPatch200ResponseHeaders{ETag: etag(sc)},
	}, nil
}

// StackScheduledTaskDelete deletes a stack's scheduled task and answers
// it as it was.
func (s Server) StackScheduledTaskDelete(ctx context.Context, req api.StackScheduledTaskDeleteRequestObject) (api.StackScheduledTaskDeleteResponseObject, error) {
	v, _, err := s.task(ctx, req.StackId, func(p kernel.Principal) (schedule.Schedule, error) {
		return s.svc.Delete(ctx, p, accessapi.ClientAddr(ctx), req.StackId, schedule.Task,
			req.ScheduledTaskId, strict.IfMatch(req.Params.IfMatch))
	})
	if err != nil {
		return nil, err
	}
	return api.StackScheduledTaskDelete200JSONResponse{Body: v}, nil
}

// StackScheduledDelete answers one of a stack's scheduled deletes.
func (s Server) StackScheduledDelete(ctx context.Context, req api.StackScheduledDeleteRequestObject) (api.StackScheduledDeleteResponseObject, error) {
	v, _, err := s.del(ctx, req.StackId, func(p kernel.Principal) (schedule.Schedule, error) {
		return s.svc.Get(ctx, p, req.StackId, schedule.Delete, req.Params.Id)
	})
	if err != nil {
		return nil, err
	}
	return api.StackScheduledDelete200JSONResponse{Body: v}, nil
}

// StackScheduledDeleteCreate creates a scheduled delete on a stack.
func (s Server) StackScheduledDeleteCreate(ctx context.Context, req api.StackScheduledDeleteCreateRequestObject) (api.StackScheduledDeleteCreateResponseObject, error) {
	v, _, err := s.del(ctx, req.StackId, func(p kernel.Principal) (schedule.Schedule, error) {
		return s.svc.Create(ctx, p, accessapi.ClientAddr(ctx), req.StackId, schedule.Delete,
			ofDelete(*req.Body))
	})
	if err != nil {
		return nil, err
	}
	return api.StackScheduledDeleteCreate201JSONResponse{Body: v}, nil
}

// StackScheduledDeleteUpdate replaces a stack's scheduled delete with its
// body.
func (s Server) StackScheduledDeleteUpdate(ctx context.Context, req api.StackScheduledDeleteUpdateRequestObject) (api.StackScheduledDeleteUpdateResponseObject, error) {
	v, sc, err := s.del(ctx, req.StackId, func(p kernel.Principal) (schedule.Schedule, error) {
		return s.svc.Update(ctx, p, accessapi.ClientAddr(ctx), req.StackId, schedule.Delete,
			req.ScheduledDeleteId, strict.IfMatch(req.Params.IfMatch), ofDelete(*req.Body))
	})
	if err != nil {
		return nil, err
	}
	return api.StackScheduledDeleteUpdate200JSONResponse{
		Body: v, Headers: api.StackScheduledDeleteUpdate200ResponseHeaders{ETag: etag(sc)},
	}, nil
}

// StackScheduledDeletePatch changes the members of a stack's scheduled
// delete its merge patch names and keeps the rest, writing the result as
// StackScheduledDeleteUpdate writes its body.
func (s Server) StackScheduledDeletePatch(ctx context.Context, req api.StackScheduledDeletePatchRequestObject) (api.StackScheduledDeletePatchResponseObject, error) {
	v, sc, err := s.del(ctx, req.StackId, func(p kernel.Principal) (schedule.Schedule, error) {
		return apply(ctx, s.svc, p, req.StackId, schedule.Delete, req.ScheduledDeleteId,
			req.Params.IfMatch, patchOf(req.Body), deleteInput,
			func(body api.ScheduledDeleteInput) (schedule.Input, error) { return ofDelete(body), nil })
	})
	if err != nil {
		return nil, err
	}
	return api.StackScheduledDeletePatch200JSONResponse{
		Body: v, Headers: api.StackScheduledDeletePatch200ResponseHeaders{ETag: etag(sc)},
	}, nil
}

// StackScheduledDeleteDelete deletes a stack's scheduled delete and
// answers it as it was.
func (s Server) StackScheduledDeleteDelete(ctx context.Context, req api.StackScheduledDeleteDeleteRequestObject) (api.StackScheduledDeleteDeleteResponseObject, error) {
	v, _, err := s.del(ctx, req.StackId, func(p kernel.Principal) (schedule.Schedule, error) {
		return s.svc.Delete(ctx, p, accessapi.ClientAddr(ctx), req.StackId, schedule.Delete,
			req.ScheduledDeleteId, strict.IfMatch(req.Params.IfMatch))
	})
	if err != nil {
		return nil, err
	}
	return api.StackScheduledDeleteDelete200JSONResponse{Body: v}, nil
}

// do runs op as the request's principal and answers its schedule as the
// stacks domain's view reads it, with its runtime configuration shown.
func (s Server) do(ctx context.Context, op func(kernel.Principal) (schedule.Schedule, error)) (stacksapi.Schedule, schedule.Schedule, error) {
	p, ok := kernel.PrincipalFrom(ctx)
	if !ok {
		//nolint:wrapcheck // a problem, answered as it is
		return stacksapi.Schedule{}, schedule.Schedule{}, problem.Unauthenticated.Error(
			"The request carries no valid credential.")
	}
	sc, err := op(p)
	if err != nil {
		return stacksapi.Schedule{}, schedule.Schedule{}, scheduleError(err)
	}
	public, err := s.svc.Public(sc)
	if err != nil {
		return stacksapi.Schedule{}, schedule.Schedule{}, err //nolint:wrapcheck // the service names it
	}
	return sc.Projection(public), sc, nil
}

func (s Server) run(ctx context.Context, op func(kernel.Principal) (schedule.Schedule, error)) (api.ScheduledRun, schedule.Schedule, error) {
	p, sc, err := s.do(ctx, op)
	if err != nil {
		return api.ScheduledRun{}, schedule.Schedule{}, err
	}
	v, err := runView(p)
	return v, sc, err
}

func (s Server) task(ctx context.Context, slug string, op func(kernel.Principal) (schedule.Schedule, error)) (api.ScheduledTask, schedule.Schedule, error) {
	p, sc, err := s.do(ctx, op)
	return taskView(p, slug), sc, err
}

func (s Server) del(ctx context.Context, slug string, op func(kernel.Principal) (schedule.Schedule, error)) (api.ScheduledDelete, schedule.Schedule, error) {
	p, sc, err := s.do(ctx, op)
	return deleteView(p, slug), sc, err
}

// patchOf is a merge patch's body as strict.Apply merges it.
func patchOf(body *api.MergePatch) map[string]any {
	if body == nil {
		return nil
	}
	return *body
}

// apply runs a merge patch of the schedule id of kind on the stack slug
// through its replace: it reads the schedule's input view with view,
// merges patch into it and writes the result, turned into the service's
// input by of, expecting the version it read.
func apply[I any](
	ctx context.Context,
	svc *schedule.Service,
	p kernel.Principal,
	slug string,
	kind schedule.Kind,
	id string,
	ifMatch *string,
	patch map[string]any,
	view func(schedule.Schedule) I,
	of func(I) (schedule.Input, error),
) (schedule.Schedule, error) {
	read := func() (I, int64, error) {
		sc, err := svc.Get(ctx, p, slug, kind, id)
		if err != nil {
			var zero I
			return zero, 0, err //nolint:wrapcheck // answered by scheduleError
		}
		return view(sc), sc.Version, nil
	}
	write := func(body I, expect kernel.Expect) (schedule.Schedule, error) {
		in, err := of(body)
		if err != nil {
			return schedule.Schedule{}, err
		}
		//nolint:wrapcheck // answered by scheduleError
		return svc.Update(ctx, p, accessapi.ClientAddr(ctx), slug, kind, id, expect, in)
	}
	return strict.Apply(strict.IfMatch(ifMatch), patch, read, write) //nolint:wrapcheck // as above
}

// scheduleError answers the service's refusals. A *kernel.Invalid and a
// stale If-Match are answered as they are.
func scheduleError(err error) error {
	if d, ok := errors.AsType[*schedule.Denied](err); ok {
		p := problem.Forbidden.New(fmt.Sprintf("You may not perform %s here.", d.Action))
		p.Action = string(d.Action)
		return &problem.Error{Problem: p}
	}
	if m, ok := errors.AsType[*schedule.Missing](err); ok {
		//nolint:wrapcheck // a problem, answered as it is
		return problem.NotFound.Error(fmt.Sprintf("No %s %q in this account.", m.Kind, m.ID))
	}
	return err
}
