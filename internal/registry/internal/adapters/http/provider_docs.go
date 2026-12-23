package http

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// docsView is pv's documentation as the API answers it: every file by key,
// and the overview's content.
func (s Server) docsView(ctx context.Context, pv port.ProviderVersion) (api.TerraformProviderDocs, error) {
	docs, err := s.providerVersions.Docs(ctx, pv.Account, pv.ID)
	if err != nil {
		return api.TerraformProviderDocs{}, err //nolint:wrapcheck // the store names the read
	}
	out := api.TerraformProviderDocs{Files: make([]api.TerraformProviderDoc, 0, len(docs))}
	for _, d := range docs {
		out.Files = append(out.Files, api.TerraformProviderDoc{
			Key: d.Key, Filename: d.Filename, Type: api.TerraformProviderDocType(d.Type),
		})
	}
	out.OverviewContent = s.providerVersions.Overview(ctx, docs)
	return out, nil
}

// TerraformProviderVersionUploadDocs replaces a version's documentation
// with the files of an archive and answers the version.
func (s Server) TerraformProviderVersionUploadDocs(
	ctx context.Context, req api.TerraformProviderVersionUploadDocsRequestObject,
) (api.TerraformProviderVersionUploadDocsResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	id, err := versionID(req.TerraformProviderVersionId)
	if err != nil {
		return nil, err
	}
	pv, err := s.providerVersions.UploadDocs(ctx, p.AccountID, id, req.Body.Archive)
	if err != nil {
		return nil, providerVersionError(err)
	}
	v, err := s.providerVersionView(ctx, p, pv)
	if err != nil {
		return nil, err
	}
	return api.TerraformProviderVersionUploadDocs200JSONResponse{Body: v}, nil
}

// TerraformProviderVersionDocsContent answers the content of one of a
// version's documentation files. The route has answered 404 for a version
// whose provider the caller cannot read.
func (s Server) TerraformProviderVersionDocsContent(
	ctx context.Context, req api.TerraformProviderVersionDocsContentRequestObject,
) (api.TerraformProviderVersionDocsContentResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	id, err := versionID(req.TerraformProviderVersionId)
	if err != nil {
		return nil, err
	}
	content, err := s.providerVersions.DocContent(ctx, p.AccountID, id, req.Params.Key)
	if err != nil {
		return nil, providerVersionError(err)
	}
	return api.TerraformProviderVersionDocsContent200JSONResponse{Body: content}, nil
}
