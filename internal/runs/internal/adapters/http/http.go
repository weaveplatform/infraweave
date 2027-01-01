package http

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/apidelta"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/middleware"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/changes"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/control"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/diagnostics"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/external"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/logs"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/review"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/traces"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/trigger"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/usage"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// Server is the runs domain's partial of the API's strict server.
type Server struct {
	trigger  *trigger.Service
	read     *read.Service
	control  *control.Service
	logs     *logs.Service
	changes  *changes.Service
	external *external.Service
	// moduleRange lists a module's runs in a range; nil answers the
	// list as unavailable.
	moduleRange *read.ModuleRange
	usage       *usage.Service
	traces      *traces.Service
	diagnostics *diagnostics.Service
}

// New returns the partial over the trigger, read, control, logs and
// changes services.
func New(t *trigger.Service, r *read.Service, c *control.Service, l *logs.Service, ch *changes.Service) Server {
	return Server{trigger: t, read: r, control: c, logs: l, changes: ch}
}

// RunTrigger creates a run on the stack, or answers the one of the same
// stack, type and commit that has not ended.
func (s Server) RunTrigger(ctx context.Context, req api.RunTriggerRequestObject) (api.RunTriggerResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	in, err := input(req.Body)
	if err != nil {
		return nil, err
	}
	v, err := s.trigger.Trigger(ctx, p, req.StackId, in)
	if err != nil {
		return nil, runError(err, req.StackId, "")
	}
	return api.RunTrigger200JSONResponse{Body: runOf(v)}, nil
}

// RunDestroyTrigger creates a destroy run on the stack, which plans the
// destroy, destroys the stack's resources and leaves the stack disabled.
// The route has decided RUN_DESTROY_TRIGGER on the stack's space.
func (s Server) RunDestroyTrigger(ctx context.Context, req api.RunDestroyTriggerRequestObject) (api.RunDestroyTriggerResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	v, err := s.trigger.DestroyTrigger(ctx, p, req.StackId)
	if err != nil {
		return nil, runError(err, req.StackId, "")
	}
	return api.RunDestroyTrigger201JSONResponse{Body: runOf(v)}, nil
}

// RunTriggerBatch triggers a tracked run on each stack the body lists,
// all or none, and answers the runs in the body's order. The route has
// decided RUN_TRIGGER in some space of the account; the trigger decides
// it in each stack's.
func (s Server) RunTriggerBatch(ctx context.Context, req api.RunTriggerBatchRequestObject) (api.RunTriggerBatchResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	var (
		stacks []trigger.BatchStack
		force  string
	)
	if b := req.Body; b != nil {
		stacks = make([]trigger.BatchStack, len(b.Stacks))
		for i, in := range b.Stacks {
			stacks[i] = trigger.BatchStack{Stack: in.Stack, CommitSHA: deref(in.CommitSha)}
		}
		if b.ForceApply != nil {
			force = string(*b.ForceApply)
		}
	}
	views, err := s.trigger.Batch(ctx, p, stacks, force)
	if err != nil {
		return nil, runError(err, "", "")
	}
	out := api.RunTriggerBatchOutput{Runs: make([]api.RunTriggerBatchRun, len(views))}
	for i, v := range views {
		id := v.Run.ID.String()
		out.Runs[i] = api.RunTriggerBatchRun{RunId: id, Run: &api.RunRef{Id: id}}
	}
	return api.RunTriggerBatch200JSONResponse{Body: out}, nil
}

// UploadLocalWorkspace starts the upload of a local workspace for a run
// proposed on the stack to preview. The route has decided
// STACK_UPLOAD_LOCAL_WORKSPACE on the stack's space.
func (s Server) UploadLocalWorkspace(ctx context.Context, req api.UploadLocalWorkspaceRequestObject) (api.UploadLocalWorkspaceResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	var (
		size int64
		sum  []byte
	)
	if req.Body != nil {
		size = req.Body.Size
		// A digest that is not hex is refused as the wrong length.
		sum, _ = hex.DecodeString(req.Body.Sha256)
	}
	up, err := s.trigger.UploadWorkspace(ctx, p, req.StackId, size, sum)
	if err != nil {
		return nil, runError(err, req.StackId, "")
	}
	headers := api.StringMap{Entries: make([]api.KeyValuePairType, 0, len(up.Header))}
	for _, h := range slices.Sorted(maps.Keys(up.Header)) {
		headers.Entries = append(headers.Entries, api.KeyValuePairType{Key: h, Value: up.Header[h]})
	}
	return api.UploadLocalWorkspace201JSONResponse{Body: api.LocalWorkspaceUpload{
		Id: up.ID.String(), UploadUrl: up.URL, UploadHeaders: headers,
	}}, nil
}

// RunProposeLocalWorkspace creates a proposed run on an uploaded local
// workspace of the stack, or answers the one on it that has not ended.
// The route has decided RUN_PROPOSE_LOCAL_WORKSPACE on the stack's space.
func (s Server) RunProposeLocalWorkspace(ctx context.Context, req api.RunProposeLocalWorkspaceRequestObject) (api.RunProposeLocalWorkspaceResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	var (
		upload string
		ovs    []lifecycle.Override
	)
	if req.Body != nil {
		upload, ovs = req.Body.Workspace, overrides(req.Body.EnvironmentVarsOverrides)
	}
	v, err := s.trigger.ProposeWorkspace(ctx, p, req.StackId, upload, ovs)
	if err != nil {
		return nil, runError(err, req.StackId, "")
	}
	return api.RunProposeLocalWorkspace200JSONResponse{Body: runOf(v)}, nil
}

// ProposeWithOverrides creates a proposed run on the stack with the
// environment overrides the body names, or, with none, answers the
// proposed run of the same commit that has not ended. The route has
// decided RUN_PROPOSE_WITH_OVERRIDES on the stack's space.
func (s Server) ProposeWithOverrides(ctx context.Context, req api.ProposeWithOverridesRequestObject) (api.ProposeWithOverridesResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	in := trigger.Input{Type: kernel.RunTypeProposed, Action: audit.RunProposeWithOverrides}
	if req.Body != nil {
		if req.Body.CommitSha != nil {
			in.CommitSHA = *req.Body.CommitSha
		}
		in.Overrides = overrides(req.Body.EnvironmentVarsOverrides)
	}
	v, err := s.trigger.Trigger(ctx, p, req.StackId, in)
	if err != nil {
		return nil, runError(err, req.StackId, "")
	}
	return api.ProposeWithOverrides201JSONResponse{Body: runOf(v)}, nil
}

// TaskCreate creates a task on the stack: a TASK run of the command the
// body names, on the stack's tracked commit. The route has decided
// TASK_CREATE on the stack's space, with the tasks feature.
func (s Server) TaskCreate(ctx context.Context, req api.TaskCreateRequestObject) (api.TaskCreateResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	var t kernel.Task
	if req.Body != nil {
		t = kernel.Task{
			Command:            req.Body.Command,
			SkipInitialization: deref(req.Body.SkipInitialization),
		}
	}
	v, err := s.trigger.Task(ctx, p, req.StackId, t)
	if _, denied := errors.AsType[*trigger.TaskDenied](err); denied || v.TaskPolicy {
		middleware.Deprecate(ctx, policyapi.TaskDeprecatedSince, policyapi.TaskDeprecationInfo)
	}
	if err != nil {
		return nil, runError(err, req.StackId, "")
	}
	return api.TaskCreate201JSONResponse{Body: runOf(v)}, nil
}

// overrides are the environment overrides a body names, in its order.
func overrides(vars *[]api.EnvironmentVariable) []lifecycle.Override {
	if vars == nil {
		return nil
	}
	out := make([]lifecycle.Override, len(*vars))
	for i, v := range *vars {
		out[i] = lifecycle.Override{Name: v.Key, Value: v.Value}
	}
	return out
}

// principal is the caller the route authenticated.
func principal(ctx context.Context) (kernel.Principal, error) {
	p, ok := kernel.PrincipalFrom(ctx)
	if !ok {
		//nolint:wrapcheck // a problem, answered as it is
		return p, problem.Unauthenticated.Error("The request carries no valid credential.")
	}
	// Stack subjects grant visibility without changing the in-run ban on
	// reading their run/task projections. Apply it before loading a view.
	if p.Kind == kernel.PrincipalRun {
		return p, forbidden(accessapi.ActionSpaceRead, "In-run API tokens cannot read runs, tasks or their logs.")
	}
	return p, nil
}

// input is a trigger's body as the trigger service takes it. A runtime
// configuration that sets its yaml beside its other properties is a
// *kernel.Invalid.
func input(body *api.RunTriggerRequest) (trigger.Input, error) {
	var in trigger.Input
	if body == nil {
		return in, nil
	}
	if body.RunType != nil {
		in.Type = kernel.RunType(*body.RunType)
	}
	if body.CommitSha != nil {
		in.CommitSHA = *body.CommitSha
	}
	if body.ForceApply != nil {
		in.ForceApply = string(*body.ForceApply)
	}
	if rc := body.RuntimeConfig; rc != nil {
		if rc.Yaml != nil && *rc != (api.RuntimeConfigInput{Yaml: rc.Yaml}) {
			return in, &kernel.Invalid{
				Detail: "A runtime configuration sets its yaml or its other properties, not both.",
				Errors: []kernel.FieldError{{
					Pointer: "/runtimeConfig/yaml", Reason: kernel.ReasonRule,
					Message: "yaml is set beside other properties.",
				}},
			}
		}
		raw, err := json.Marshal(rc)
		if err != nil {
			return in, fmt.Errorf("runs: encode the runtime configuration: %w", err)
		}
		in.RuntimeConfig = raw
	}
	return in, nil
}

// runError answers the refusals of the run operations; slug is the stack
// the request names and run the run, if any. A stack another caller has
// locked is resource-locked naming the holder, as the stacks domain
// answers it, since no binding the caller could gain lifts it. A
// *kernel.Invalid is answered as it is.
//
// ref: decision 0003 § "Problem types"
func runError(err error, slug, run string) error {
	if denied, ok := errors.AsType[*policyapi.SampleDenied](err); ok {
		return forbidden(accessapi.Action(denied.Action), denied.Detail())
	}
	if errors.Is(err, policyapi.ErrSampleMissing) {
		return problem.NotFound.Error("No retained policy evidence is available.") //nolint:wrapcheck // public HTTP problem
	}
	if denied, ok := errors.AsType[*trigger.TaskDenied](err); ok {
		return problem.Forbidden.Error(denied.Message) //nolint:wrapcheck // the committed policy refusal
	}
	if denied, ok := errors.AsType[*trigger.RuntimeConfigDenied](err); ok {
		return forbidden(denied.Action, denied.Error())
	}
	if l, ok := errors.AsType[*lifecycle.Locked](err); ok {
		p := problem.ResourceLocked.New(
			fmt.Sprintf("The stack is locked by %s; only its holder creates runs on it.", l.By))
		p.LockedBy = l.By
		return &problem.Error{Problem: p}
	}
	if u, ok := errors.AsType[*stacksapi.Undestroyable](err); ok {
		if u.LockedBy == "" {
			return problem.InvalidState.Error(u.Detail) //nolint:wrapcheck // a problem, answered as it is
		}
		p := problem.ResourceLocked.New(u.Detail)
		p.LockedBy = u.LockedBy
		return &problem.Error{Problem: p}
	}
	if b, ok := errors.AsType[*control.Blocked](err); ok {
		if b.Action == accessapi.ActionRunReview {
			return forbidden(b.Action, "Reviewing a run needs RUN_REVIEW in its stack's space.")
		}
		return forbidden(b.Action, fmt.Sprintf(
			"The run holds the stack's lock; acting on it needs %s.", b.Action))
	}
	if r, ok := errors.AsType[*control.Refused](err); ok {
		//nolint:wrapcheck // a problem, answered as it is
		return problem.InvalidState.Error(fmt.Sprintf("The run is %s; %s.", r.State, r.Needs))
	}
	switch {
	case errors.Is(err, lifecycle.ErrConflict):
		return problem.InvalidState.Error("The run moved since it was read; read its current state before reviewing again.") //nolint:wrapcheck // shared state conflict response
	case errors.Is(err, control.ErrBlocking):
		return forbidden(accessapi.ActionRunCancelBlocking,
			"The run holds the stack's lock; canceling it needs RUN_CANCEL_BLOCKING.")
	case errors.Is(err, control.ErrState):
		//nolint:wrapcheck // a problem, answered as it is
		return problem.InvalidState.Error("The run's state does not allow this; " +
			"a cancel needs a run that has not started, a priority one that has not ended, " +
			"a confirm or discard one that waits for confirmation.")
	case errors.Is(err, control.ErrNoHolder):
		//nolint:wrapcheck // as above
		return problem.NotFound.Error(fmt.Sprintf(
			"No run holds stack %q's lock; name the run to act on.", slug))
	case errors.Is(err, read.ErrNotFound):
		//nolint:wrapcheck // as above
		return problem.NotFound.Error(fmt.Sprintf("No run %q in this account.", run))
	case errors.Is(err, logs.ErrRunning):
		//nolint:wrapcheck // as above
		return problem.InvalidState.Error(
			"The run has not ended; its logs are deleted once it has.")
	case errors.Is(err, changes.ErrExpired):
		//nolint:wrapcheck // as above
		return problem.InvalidState.Error("The run's changes have expired with its artifacts.")
	case errors.Is(err, lifecycle.ErrDisabled):
		//nolint:wrapcheck // a problem, answered as it is
		return problem.InvalidState.Error("The stack is disabled; enable it to trigger runs.")
	case errors.Is(err, lifecycle.ErrDeleting):
		//nolint:wrapcheck // as above
		return problem.InvalidState.Error(
			"The stack is being deleted; it runs nothing but its destroy run.")
	case errors.Is(err, trigger.ErrLocalPreview):
		//nolint:wrapcheck // as above
		return problem.Forbidden.Error(fmt.Sprintf(
			"Stack %q does not allow local previews; set its localPreviewEnabled.", slug))
	case errors.Is(err, trigger.ErrNoCommit):
		//nolint:wrapcheck // as above
		return problem.InvalidState.Error(
			"The stack tracks no commit yet; name one with commitSha or sync the stack.")
	case errors.Is(err, runsapi.ErrModuleNoCommit):
		//nolint:wrapcheck // as above
		return problem.InvalidState.Error("The module tracks no commit yet; write its branch to track its head.")
	case errors.Is(err, stacksapi.ErrNotFound), errors.Is(err, runsapi.ErrNoModule):
		//nolint:wrapcheck // as above
		return problem.NotFound.Error(fmt.Sprintf("No stack %q in this account.", slug))
	}
	return err
}

// deref is *p, or T's zero value when p is nil.
func deref[T any](p *T) T {
	if p == nil {
		var zero T
		return zero
	}
	return *p
}

// forbidden is a 403 that names the action the caller lacks.
func forbidden(a accessapi.Action, detail string) error {
	p := problem.Forbidden.New(detail)
	p.Action = string(a)
	return &problem.Error{Problem: p}
}

// runOf is v as the API answers a run.
func runOf(v read.View) api.Run {
	flags := v.Flags
	if flags == nil {
		flags = []string{}
	}
	r := v.Run
	history := make([]api.RunStateTransition, len(v.History))
	for i, st := range v.History {
		version := int32(st.Sequence) //nolint:gosec // a run's transitions are few
		h := api.RunStateTransition{
			HasLogs: st.HasLogs, Note: st.Note, State: api.RunState(st.State),
			StateVersion: &version, Terminal: st.State.Terminal(), Timestamp: unix(st.At.Unix()),
			Username: st.Username,
		}
		if st.Until != nil {
			until := unix(st.Until.Unix())
			h.Until = &until
		}
		history[i] = h
	}
	var force *api.ForceApplyMode
	if r.ForceApply != "" {
		m := api.ForceApplyMode(r.ForceApply)
		force = &m
	}
	var triggeredBy *string
	if r.TriggeredBy != "" {
		triggeredBy = &r.TriggeredBy
	}
	allowed := make([]api.Action, len(v.Actions))
	for i, a := range v.Actions {
		allowed[i] = api.Action(a)
	}
	var command *string
	if r.Task != nil {
		command = &r.Task.Command
	}
	stack, title := v.Stack.Slug, r.Commit.Message
	if r.Module != nil {
		stack = r.Module.Slug
	}
	if r.Title != "" {
		title = r.Title
	}
	comments := make([]api.RunComment, len(v.Comments))
	for i, c := range v.Comments {
		comments[i] = commentOf(c)
	}
	return api.Run{
		AllowedActions: allowed,
		Branch:         r.Commit.Branch,
		CanPromote:     v.Guards.Promote == "",
		CanRetry:       v.Guards.Retry == "",
		CanConfirm:     v.Guards.Confirm == "",
		ConfirmBlocker: optional(v.Guards.Confirm),
		NeedsApproval:  v.NeedsApproval,
		Command:        command,
		Comments:       comments,
		Commit: api.Commit{
			Hash: r.Commit.Hash, Tag: r.Commit.Tag, Url: r.Commit.URL, Message: r.Commit.Message,
			AuthorName: r.Commit.AuthorName, AuthorLogin: r.Commit.AuthorLogin,
			Timestamp: unix(r.Commit.Timestamp.Unix()),
		},
		Commits:                   r.Bundled(),
		CreatedAt:                 unix(r.CreatedAt.Unix()),
		Delta:                     apidelta.Of(r.Delta),
		DependsOn:                 linksOf(v.Chain.DependsOn),
		DeletesStack:              v.DeletesStack,
		DriftDetection:            r.DriftDetection,
		Expired:                   v.Expired,
		ExternalDependencies:      externalOf(v.External),
		Finished:                  r.State.Terminal(),
		ForceApplyMode:            force,
		History:                   history,
		Id:                        r.ID.String(),
		IsDependedOnBy:            linksOf(v.Chain.DependedOnBy),
		IsMostRecent:              v.Place.MostRecent,
		Next:                      refOf(v.Place.Next),
		Previous:                  refOf(v.Place.Previous),
		PlanPoliciesOutcomes:      planOutcomesOf(v.PlanOutcomes),
		PluginLogs:                []api.PluginLogsResponse{},
		PolicyReceipts:            receiptsOf(v.PolicyReceipts),
		Flags:                     &flags,
		PriorityPreset:            api.RunPriorityPreset(r.Priority),
		PromoteBlocker:            sentence(v.Guards.Promote),
		RetryBlocker:              sentence(v.Guards.Retry),
		Reviews:                   reviewsOf(v.Reviews),
		RuntimeConfig:             resolvedOf(r.ResolvedConfig),
		CustomRuntimeConfig:       customOf(r.RuntimeConfig),
		StackId:                   stack,
		State:                     api.RunState(r.State),
		SupportsDetailedResources: v.DetailedResources,
		ObservabilityStatus: &api.RunObservabilityStatus{
			Traces:  api.ObservabilityProcessingStatus(v.Traces),
			Metrics: api.ObservabilityProcessingStatus(v.Metrics),
		},
		WorkerFindings: findingsOf(v),
		Title:          title,
		ExpectFailure:  r.ExpectFailure,
		TriggeredBy:    triggeredBy,
		TriggeredRuns:  linksOf(v.Chain.Triggered),
		Type:           api.RunType(r.Type),
		UpdatedAt:      unix(r.UpdatedAt.Unix()),
		WorkflowId:     r.WorkflowID().String(),
	}
}

// optional is s, nil when it is empty.
func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// refOf names the run id, nil for none.
func refOf(id *kernel.ULID) *api.RunRef {
	if id == nil {
		return nil
	}
	return &api.RunRef{Id: id.String()}
}

// linksOf is the runs at the other ends of a run's dependency edges as
// the API answers them.
func linksOf(links []read.Linked) []api.RunDependency {
	out := make([]api.RunDependency, len(links))
	for i, l := range links {
		out[i] = api.RunDependency{
			Id: l.ID.String(), RunId: l.Run.String(), State: api.RunState(l.State),
			StackId: l.Stack.Slug, StackName: l.Stack.Name, RunUpdatedAt: unix(l.UpdatedAt.Unix()),
		}
	}
	return out
}

func reviewsOf(records []review.Record) []api.RunReview {
	out := make([]api.RunReview, 0, len(records))
	for _, r := range records {
		out = append(out, reviewOf(r))
	}
	return out
}

func reviewOf(r review.Record) api.RunReview {
	return api.RunReview{
		Id: r.ID.String(), Author: r.Facts.Author, Decision: api.RunReviewDecision(r.Decision), Note: r.Note,
		State: api.RunState(r.State), StateVersion: r.StateVersion, Timestamp: unix(r.CreatedAt.Unix()),
	}
}

// unix is a Unix time in seconds as the API's int32 fields carry it,
// which hold seconds until 2038.
func unix(s int64) int32 { return int32(s) } //nolint:gosec // as above
