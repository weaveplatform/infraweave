package http

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/strict"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/module"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// ModuleUpdateV2 replaces a module's source and settings with its input's.
func (s Server) ModuleUpdateV2(ctx context.Context, req api.ModuleUpdateV2RequestObject) (api.ModuleUpdateV2ResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	m, err := s.svc.Update(ctx, p, req.ModuleId, strict.IfMatch(req.Params.IfMatch), updateInput(*req.Body))
	if err != nil {
		return nil, moduleError(err)
	}
	v, err := s.view(ctx, p, m)
	if err != nil {
		return nil, err
	}
	return api.ModuleUpdateV2200JSONResponse{
		Body: v, Headers: api.ModuleUpdateV2200ResponseHeaders{ETag: etag(m)},
	}, nil
}

// ModulePatch changes the fields its merge patch names and keeps the
// rest, writing the result as ModuleUpdateV2 writes its body.
func (s Server) ModulePatch(ctx context.Context, req api.ModulePatchRequestObject) (api.ModulePatchResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	var patch map[string]any
	if req.Body != nil {
		patch = *req.Body
	}
	read := func() (api.ModuleUpdateV2Input, int64, error) {
		m, err := s.svc.Module(ctx, p.AccountID, req.ModuleId)
		if err != nil {
			return api.ModuleUpdateV2Input{}, 0, err //nolint:wrapcheck // answered by moduleError
		}
		slugs, err := s.spaces.Slugs(ctx, p.AccountID)
		if err != nil {
			return api.ModuleUpdateV2Input{}, 0, err //nolint:wrapcheck // the access domain names it
		}
		shared, err := s.sharedAccounts(ctx, m)
		if err != nil {
			return api.ModuleUpdateV2Input{}, 0, err
		}
		return inputView(m, slugs[m.Space], shared), m.Version, nil
	}
	write := func(body api.ModuleUpdateV2Input, expect kernel.Expect) (port.Module, error) {
		return s.svc.Update(ctx, p, req.ModuleId, expect, updateInput(body)) //nolint:wrapcheck // as above
	}
	m, err := strict.Apply(strict.IfMatch(req.Params.IfMatch), patch, read, write)
	if err != nil {
		return nil, moduleError(err)
	}
	v, err := s.view(ctx, p, m)
	if err != nil {
		return nil, err
	}
	return api.ModulePatch200JSONResponse{
		Body: v, Headers: api.ModulePatch200ResponseHeaders{ETag: etag(m)},
	}, nil
}

// updateInput is a moduleUpdateV2 body as the service takes it; a body
// that leaves out sharedAccounts shares the module with no account.
//
// ref: decision 0022 § "Updates"; capture C356
func updateInput(b api.ModuleUpdateV2Input) module.UpdateInput {
	shared := []string{}
	if b.SharedAccounts != nil {
		shared = *b.SharedAccounts
	}
	in := module.UpdateInput{
		Repository: b.Repository, RepositoryURL: b.RepositoryURL, VCSIntegration: b.VcsIntegrationId,
		Settings: module.Settings{
			Branch: b.Branch, Description: b.Description, ProjectRoot: b.ProjectRoot,
			Administrative: b.Administrative, GithubDeploy: b.GithubActionDeploy,
			LocalPreview: b.LocalPreviewEnabled, Protected: b.ProtectFromDeletion,
			RunnerImage: b.RunnerImage, SkipVendor: b.SkipVendorBinaryDownload,
			WorkerPool:     b.WorkerPool,
			SharedAccounts: &shared,
		},
	}
	if b.Namespace != nil {
		in.Namespace = *b.Namespace
	}
	if b.Provider != nil {
		in.Provider = string(*b.Provider)
	}
	if b.Space != nil {
		in.Settings.Space = *b.Space
	}
	if b.Labels != nil {
		in.Settings.Labels = *b.Labels
	}
	if b.GitSparseCheckoutPaths != nil {
		in.Settings.SparsePaths = *b.GitSparseCheckoutPaths
	}
	if b.WorkflowTool != nil {
		tool := string(*b.WorkflowTool)
		in.Settings.WorkflowTool = &tool
	}
	return in
}

// inputView is m as a moduleUpdateV2 body, in space and shared to the
// accounts shared names, which a merge patch changes.
func inputView(m port.Module, space string, shared []string) api.ModuleUpdateV2Input {
	provider := api.VCSProvider(m.Provider)
	tool := api.TerraformWorkflowTool(m.WorkflowTool)
	labels := m.Labels
	v := api.ModuleUpdateV2Input{
		Repository: m.Repository, RepositoryURL: m.RepositoryURL, Branch: m.Branch,
		Namespace: &m.Namespace, Provider: &provider, Space: &space, Labels: &labels,
		Description: m.Description, ProjectRoot: m.ProjectRoot, RunnerImage: m.RunnerImage,
		Administrative: &m.Administrative, GithubActionDeploy: &m.GithubDeploy,
		LocalPreviewEnabled: &m.LocalPreview, ProtectFromDeletion: &m.Protected,
		SkipVendorBinaryDownload: &m.SkipVendor, WorkflowTool: &tool,
		SharedAccounts: &shared,
	}
	if m.VCSIntegration != nil {
		id := m.VCSIntegration.String()
		v.VcsIntegrationId = &id
	}
	if m.SparsePaths != nil {
		v.GitSparseCheckoutPaths = &m.SparsePaths
	}
	if m.WorkerPool != nil {
		pool := m.WorkerPool.String()
		v.WorkerPool = &pool
	}
	return v
}

// ModuleDisable disables a module.
func (s Server) ModuleDisable(ctx context.Context, req api.ModuleDisableRequestObject) (api.ModuleDisableResponseObject, error) {
	v, err := s.setDisabled(ctx, req.ModuleId, true)
	if err != nil {
		return nil, err
	}
	return api.ModuleDisable200JSONResponse{Body: v}, nil
}

// ModuleEnable enables a module again.
func (s Server) ModuleEnable(ctx context.Context, req api.ModuleEnableRequestObject) (api.ModuleEnableResponseObject, error) {
	v, err := s.setDisabled(ctx, req.ModuleId, false)
	if err != nil {
		return nil, err
	}
	return api.ModuleEnable200JSONResponse{Body: v}, nil
}

func (s Server) setDisabled(ctx context.Context, slug string, disabled bool) (api.Module, error) {
	p, err := principal(ctx)
	if err != nil {
		return api.Module{}, err
	}
	m, err := s.svc.SetDisabled(ctx, p, slug, disabled)
	if err != nil {
		return api.Module{}, moduleError(err)
	}
	return s.view(ctx, p, m)
}

// ModulePublish makes a module readable by anyone, for good, and answers
// it.
func (s Server) ModulePublish(ctx context.Context, req api.ModulePublishRequestObject) (api.ModulePublishResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	m, err := s.svc.Publish(ctx, p, req.ModuleId)
	if err != nil {
		return nil, moduleError(err)
	}
	v, err := s.view(ctx, p, m)
	if err != nil {
		return nil, err
	}
	return api.ModulePublish200JSONResponse{Body: v}, nil
}

// ModuleDelete deletes a module and answers it as it was.
func (s Server) ModuleDelete(ctx context.Context, req api.ModuleDeleteRequestObject) (api.ModuleDeleteResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	m, err := s.svc.Delete(ctx, p, req.ModuleId, strict.IfMatch(req.Params.IfMatch))
	if err != nil {
		return nil, moduleError(err)
	}
	v, err := s.view(ctx, p, m)
	if err != nil {
		return nil, err
	}
	return api.ModuleDelete200JSONResponse{Body: v}, nil
}
