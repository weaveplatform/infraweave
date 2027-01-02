package stackshttp

import (
	"context"
	"errors"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/strict"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/stacks/core/dependency"
)

// StackDependency answers the dependency of the stack that id names, or
// the stack's dependency on dependsOnStackId.
func (s Server) StackDependency(ctx context.Context, req api.StackDependencyRequestObject) (api.StackDependencyResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	d, err := s.graph.Of(ctx, p, req.StackId, req.Params.Id, req.Params.DependsOnStackId)
	if err != nil {
		return nil, dependencyError(err, idOf(req.Params.Id))
	}
	v, err := s.dependencyView(ctx, p, d.Dependency)
	if err != nil {
		return nil, err
	}
	return api.StackDependency200JSONResponse{Body: v}, nil
}

// StackDependencyCreate makes one stack depend on another.
func (s Server) StackDependencyCreate(ctx context.Context, req api.StackDependencyCreateRequestObject) (api.StackDependencyCreateResponseObject, error) {
	ds, err := s.createDependencies(ctx, []api.StackDependencyInput{*req.Body}, func(int) string { return "" })
	if err != nil {
		return nil, err
	}
	return api.StackDependencyCreate201JSONResponse{Body: ds[0]}, nil
}

// StackDependenciesCreateInBatch creates every dependency the body lists,
// or none.
func (s Server) StackDependenciesCreateInBatch(ctx context.Context, req api.StackDependenciesCreateInBatchRequestObject) (api.StackDependenciesCreateInBatchResponseObject, error) {
	ds, err := s.createDependencies(ctx, req.Body.Dependencies, func(i int) string {
		return fmt.Sprintf("/dependencies/%d", i)
	})
	if err != nil {
		return nil, err
	}
	return api.StackDependenciesCreateInBatch201JSONResponse{Body: ds}, nil
}

func (s Server) createDependencies(ctx context.Context, body []api.StackDependencyInput, at func(int) string) ([]api.StackDependency, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	ins := make([]dependency.Input, len(body))
	for i, b := range body {
		ins[i] = dependency.Input{
			Stack: b.StackId, DependsOn: b.DependsOnStackId,
			TriggerAlways: b.TriggerAlways != nil && *b.TriggerAlways,
		}
	}
	ds, err := s.graph.Create(ctx, p, ins, at)
	if err != nil {
		return nil, dependencyError(err, "")
	}
	return s.dependencyViews(ctx, p, ds)
}

// StackDependencyUpdate sets a dependency's triggerAlways.
func (s Server) StackDependencyUpdate(ctx context.Context, req api.StackDependencyUpdateRequestObject) (api.StackDependencyUpdateResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	d, err := s.graph.Update(ctx, p, req.StackDependencyId, strict.IfMatch(req.Params.IfMatch),
		req.Body.TriggerAlways)
	if err != nil {
		return nil, dependencyError(err, req.StackDependencyId)
	}
	v, err := s.dependencyView(ctx, p, d.Dependency)
	if err != nil {
		return nil, err
	}
	return api.StackDependencyUpdate200JSONResponse{
		Body: v, Headers: api.StackDependencyUpdate200ResponseHeaders{ETag: dependencyTag(d)},
	}, nil
}

// StackDependencyPatch merges its body into a dependency's update input
// and writes the result as StackDependencyUpdate does.
func (s Server) StackDependencyPatch(ctx context.Context, req api.StackDependencyPatchRequestObject) (api.StackDependencyPatchResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	var patch map[string]any
	if req.Body != nil {
		patch = *req.Body
	}
	read := func() (api.StackDependencyUpdateInputBody, int64, error) {
		d, err := s.graph.Get(ctx, p, req.StackDependencyId)
		return api.StackDependencyUpdateInputBody{TriggerAlways: d.TriggerAlways}, d.Version, err //nolint:wrapcheck // answered below
	}
	write := func(in api.StackDependencyUpdateInputBody, expect kernel.Expect) (dependency.Dependency, error) {
		return s.graph.Update(ctx, p, req.StackDependencyId, expect, in.TriggerAlways) //nolint:wrapcheck // answered below
	}
	d, err := strict.Apply(strict.IfMatch(req.Params.IfMatch), patch, read, write)
	if err != nil {
		return nil, dependencyError(err, req.StackDependencyId)
	}
	v, err := s.dependencyView(ctx, p, d.Dependency)
	if err != nil {
		return nil, err
	}
	return api.StackDependencyPatch200JSONResponse{
		Body: v, Headers: api.StackDependencyPatch200ResponseHeaders{ETag: dependencyTag(d)},
	}, nil
}

// StackDependencyDelete deletes a dependency with its references and
// answers it as it was.
func (s Server) StackDependencyDelete(ctx context.Context, req api.StackDependencyDeleteRequestObject) (api.StackDependencyDeleteResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	d, err := s.graph.Delete(ctx, p, req.StackDependencyId, strict.IfMatch(req.Params.IfMatch))
	if err != nil {
		return nil, dependencyError(err, req.StackDependencyId)
	}
	v, err := s.dependencyView(ctx, p, d.Dependency)
	if err != nil {
		return nil, err
	}
	return api.StackDependencyDelete200JSONResponse{Body: v}, nil
}

// StackDependenciesAddReference adds one reference to a dependency.
func (s Server) StackDependenciesAddReference(ctx context.Context, req api.StackDependenciesAddReferenceRequestObject) (api.StackDependenciesAddReferenceResponseObject, error) {
	refs, err := s.addReferences(ctx, req.StackDependencyId,
		[]api.StackDependencyReferenceInput{*req.Body}, func(int) string { return "" })
	if err != nil {
		return nil, err
	}
	return api.StackDependenciesAddReference201JSONResponse{Body: refs[0]}, nil
}

// StackDependenciesAddReferences adds every reference the body lists to a
// dependency, or none.
func (s Server) StackDependenciesAddReferences(ctx context.Context, req api.StackDependenciesAddReferencesRequestObject) (api.StackDependenciesAddReferencesResponseObject, error) {
	refs, err := s.addReferences(ctx, req.StackDependencyId, req.Body.References, func(i int) string {
		return fmt.Sprintf("/references/%d", i)
	})
	if err != nil {
		return nil, err
	}
	return api.StackDependenciesAddReferences201JSONResponse{Body: refs}, nil
}

func (s Server) addReferences(ctx context.Context, id string, body []api.StackDependencyReferenceInput, at func(int) string) ([]api.StackDependencyReference, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	ins := make([]dependency.ReferenceInput, len(body))
	for i, b := range body {
		ins[i] = referenceInput(b.OutputName, b.InputName, b.Type, b.TriggerAlways, b.Expression)
	}
	refs, err := s.graph.AddReferences(ctx, p, id, ins, at)
	if err != nil {
		return nil, dependencyError(err, id)
	}
	return referenceViews(refs), nil
}

// StackDependenciesUpdateReference replaces one reference's fields.
func (s Server) StackDependenciesUpdateReference(
	ctx context.Context,
	req api.StackDependenciesUpdateReferenceRequestObject,
) (api.StackDependenciesUpdateReferenceResponseObject, error) {
	b := req.Body
	refs, err := s.updateReferences(ctx, []dependency.ReferenceUpdate{{
		ID:             req.ReferenceId,
		ReferenceInput: referenceInput(b.OutputName, b.InputName, b.Type, b.TriggerAlways, b.Expression),
	}}, func(int) string { return "" })
	if err != nil {
		return nil, err
	}
	return api.StackDependenciesUpdateReference200JSONResponse{Body: refs[0]}, nil
}

// StackDependenciesUpdateReferences replaces the fields of every
// reference the body lists, or of none.
func (s Server) StackDependenciesUpdateReferences(
	ctx context.Context,
	req api.StackDependenciesUpdateReferencesRequestObject,
) (api.StackDependenciesUpdateReferencesResponseObject, error) {
	ups := make([]dependency.ReferenceUpdate, len(req.Body.References))
	for i, b := range req.Body.References {
		ups[i] = dependency.ReferenceUpdate{
			ID:             b.Id,
			ReferenceInput: referenceInput(b.OutputName, b.InputName, b.Type, b.TriggerAlways, b.Expression),
		}
	}
	refs, err := s.updateReferences(ctx, ups, func(i int) string { return fmt.Sprintf("/references/%d", i) })
	if err != nil {
		return nil, err
	}
	return api.StackDependenciesUpdateReferences200JSONResponse{Body: refs}, nil
}

func (s Server) updateReferences(ctx context.Context, ups []dependency.ReferenceUpdate, at func(int) string) ([]api.StackDependencyReference, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	refs, err := s.graph.UpdateReferences(ctx, p, ups, at)
	if err != nil {
		return nil, dependencyError(err, "")
	}
	return referenceViews(refs), nil
}

// StackDependenciesDeleteReference deletes one reference and answers it as
// it was.
func (s Server) StackDependenciesDeleteReference(
	ctx context.Context,
	req api.StackDependenciesDeleteReferenceRequestObject,
) (api.StackDependenciesDeleteReferenceResponseObject, error) {
	refs, err := s.deleteReferences(ctx, []string{req.ReferenceId})
	if err != nil {
		return nil, err
	}
	return api.StackDependenciesDeleteReference200JSONResponse{Body: refs[0]}, nil
}

// StackDependenciesDeleteReferences deletes every reference ids names, or
// none, and answers them as they were.
func (s Server) StackDependenciesDeleteReferences(
	ctx context.Context,
	req api.StackDependenciesDeleteReferencesRequestObject,
) (api.StackDependenciesDeleteReferencesResponseObject, error) {
	refs, err := s.deleteReferences(ctx, req.Params.Ids)
	if err != nil {
		return nil, err
	}
	return api.StackDependenciesDeleteReferences200JSONResponse{Body: refs}, nil
}

func (s Server) deleteReferences(ctx context.Context, ids []string) ([]api.StackDependencyReference, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	refs, err := s.graph.DeleteReferences(ctx, p, ids)
	if err != nil {
		return nil, dependencyError(err, "")
	}
	return referenceViews(refs), nil
}

func referenceInput(output, input string, typ *api.ConfigType, trigger *bool, expression *string) dependency.ReferenceInput {
	in := dependency.ReferenceInput{
		OutputName: output, InputName: input, TriggerAlways: trigger != nil && *trigger,
		Expression: expression,
	}
	if typ != nil {
		t := string(*typ)
		in.Type = &t
	}
	return in
}

func referenceViews(refs []stacksapi.Reference) []api.StackDependencyReference {
	out := make([]api.StackDependencyReference, len(refs))
	for i, r := range refs {
		out[i] = api.StackDependencyReference{
			Id: r.ID.String(), OutputName: r.OutputName, InputName: r.InputName,
			Type: api.ConfigType(r.Type), TriggerAlways: r.TriggerAlways, Expression: r.Expression,
		}
	}
	return out
}

func (s Server) dependencyView(ctx context.Context, p kernel.Principal, d stacksapi.Dependency) (api.StackDependency, error) {
	vs, err := s.dependencyViews(ctx, p, []dependency.Dependency{{Dependency: d}})
	if err != nil {
		return api.StackDependency{}, err
	}
	return vs[0], nil
}

func (s Server) dependencyViews(ctx context.Context, p kernel.Principal, ds []dependency.Dependency) ([]api.StackDependency, error) {
	slugs, err := s.spaces.Slugs(ctx, p.AccountID)
	if err != nil {
		return nil, err //nolint:wrapcheck // the access domain names the read
	}
	all := make([]stacksapi.Dependency, len(ds))
	for i, d := range ds {
		all[i] = d.Dependency
	}
	vendors, err := s.vendorConfigs(ctx, p.AccountID, s.resolver(), all)
	if err != nil {
		return nil, err
	}
	return dependencyViewsOf(all, slugs, vendors), nil
}

// resolver resolves releases for one request.
func (s Server) resolver() resolver {
	return resolver{catalog: s.catalog, seen: map[resolution]*string{}}
}

// vendorConfigs are the vendorConfig of each stack ds name, as that
// stack's own view answers it, read at once.
func (s Server) vendorConfigs(ctx context.Context, acct kernel.AccountID, releases resolver, ds []stacksapi.Dependency) (map[kernel.ULID]*api.StackConfigVendor, error) {
	ids := make([]kernel.ULID, 0, 2*len(ds))
	for _, d := range ds {
		ids = append(ids, d.Stack.ID, d.DependsOn.ID)
	}
	stacks, err := s.stacks.ReadAll(ctx, acct, ids)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	out := make(map[kernel.ULID]*api.StackConfigVendor, len(stacks))
	for id, st := range stacks {
		versions, err := releases.versions(ctx, st)
		if err != nil {
			return nil, err
		}
		if out[id], err = vendorView(st, versions); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// dependencyOf is d as the API answers it, with each stack by slug and
// its space by slug in slugs, and its vendorConfig in vendors. No stack is managed by a template
// deployment, so none is locked by one.
func dependencyOf(d stacksapi.Dependency, slugs map[kernel.ULID]string, vendors map[kernel.ULID]*api.StackConfigVendor) api.StackDependency {
	detail := func(st stacksapi.Stack) api.StackDependencyDetail {
		return api.StackDependencyDetail{
			Id: st.Slug, Name: st.Name, Space: api.SpaceRef{Id: slugs[st.Space]},
			VendorConfig: vendors[st.ID],
		}
	}
	refs := referenceViews(d.References)
	return api.StackDependency{
		Id: d.ID.String(), Stack: detail(d.Stack), DependsOnStack: detail(d.DependsOn),
		TriggerAlways: d.TriggerAlways, References: refs,
		ReferenceCount: int32(len(refs)), //nolint:gosec // a dependency maps far fewer inputs than int32 holds
	}
}

func dependencyViewsOf(ds []stacksapi.Dependency, slugs map[kernel.ULID]string, vendors map[kernel.ULID]*api.StackConfigVendor) []api.StackDependency {
	out := make([]api.StackDependency, len(ds))
	for i, d := range ds {
		out[i] = dependencyOf(d, slugs, vendors)
	}
	return out
}

// dependencyTag is d's entity tag, which an If-Match names to change it.
func dependencyTag(d dependency.Dependency) *string {
	t := strict.ETag(d.Version)
	return &t
}

func idOf(id *string) string {
	if id == nil {
		return ""
	}
	return *id
}

// dependencyError answers the graph's refusals; id is the dependency a
// not found error names. A *kernel.Invalid, a *stack.Denied and a stale
// If-Match answer as the stacks' do.
func dependencyError(err error, id string) error {
	if errors.Is(err, dependency.ErrNoDependency) {
		//nolint:wrapcheck // a problem, answered as it is
		return problem.NotFound.Error(fmt.Sprintf("No stack dependency %q in this account.", id))
	}
	if r, ok := errors.AsType[*dependency.NoReference](err); ok {
		//nolint:wrapcheck // as above
		return problem.NotFound.Error(fmt.Sprintf("No stack dependency reference %q in this account.", r.ID))
	}
	if n, ok := errors.AsType[*dependency.NoStack](err); ok {
		//nolint:wrapcheck // as above
		return problem.NotFound.Error(fmt.Sprintf("No stack %q in this account.", n.Slug))
	}
	if e, ok := errors.AsType[*dependency.Exists](err); ok {
		return problem.AlreadyExists.Error(e.Detail) //nolint:wrapcheck // as above
	}
	if d, ok := errors.AsType[*dependency.Deleting](err); ok {
		//nolint:wrapcheck // as above
		return problem.InvalidState.Error(fmt.Sprintf(
			"Stack %s is being deleted; it takes no new dependency.", d.Slug))
	}
	return stackError(err, "")
}
