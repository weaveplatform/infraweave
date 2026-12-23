package http

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/strict"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/provider"
)

// WithProviderVersions is s serving the account's Terraform provider
// versions through versions.
func (s Server) WithProviderVersions(versions *provider.Versions) Server {
	s.providerVersions = versions
	return s
}

// FileURLs answers a short-lived URL that serves an object of the modules
// store to a client with no credential; protocol.Handler is one.
type FileURLs interface {
	// FileURL answers objectstore.ErrNotFound for an object the store does
	// not hold.
	FileURL(ctx context.Context, key string) (string, error)
}

// WithFileURLs is s answering a version's artifacts through files.
func (s Server) WithFileURLs(files FileURLs) Server {
	s.files = files
	return s
}

// TerraformProviderVersionArtifactDownloadUrl answers a URL of one of a
// version's artifacts. The route has answered 404 for a version whose
// provider the caller cannot read. A file deleted since the version was
// read answers as one the version does not list.
func (s Server) TerraformProviderVersionArtifactDownloadUrl(
	ctx context.Context, req api.TerraformProviderVersionArtifactDownloadUrlRequestObject,
) (api.TerraformProviderVersionArtifactDownloadUrlResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	id, err := versionID(req.TerraformProviderVersionId)
	if err != nil {
		return nil, err
	}
	key, err := s.providerVersions.Artifact(ctx, p.AccountID, id, req.Params.Filename)
	if err != nil {
		return nil, providerVersionError(err)
	}
	u, err := s.files.FileURL(ctx, key)
	if errors.Is(err, objectstore.ErrNotFound) {
		return nil, providerVersionError(&provider.Missing{Kind: "artifact", ID: req.Params.Filename})
	}
	if err != nil {
		return nil, err //nolint:wrapcheck // the file URL names its fault
	}
	return api.TerraformProviderVersionArtifactDownloadUrl200JSONResponse{Body: u}, nil
}

// TerraformProviderVersionCreate creates a draft version of the provider
// its body names and answers the URLs its checksum file and signature are
// uploaded at, which only this answer carries.
func (s Server) TerraformProviderVersionCreate(ctx context.Context, req api.TerraformProviderVersionCreateRequestObject) (api.TerraformProviderVersionCreateResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	in := req.Body.Input
	c, err := s.providerVersions.Create(ctx, p, req.Body.Provider, provider.VersionInput{
		Number: in.Number, ProtocolVersions: in.ProtocolVersions, SigningKeyID: in.SigningKeyId,
		SumsSHA256: in.ShaSumsFileSHA, SumsSize: in.ShaSumsFileSize,
		SignatureSHA256: in.SignatureFileSHA, SignatureSize: in.SignatureFileSize,
	})
	if err != nil {
		return nil, providerVersionError(err)
	}
	v, err := s.providerVersionView(ctx, p, c.Version)
	if err != nil {
		return nil, err
	}
	return api.TerraformProviderVersionCreate201JSONResponse{Body: api.NewTerraformProviderVersion{
		Version:             &v,
		Sha256SumsUploadURL: c.Sums.URL, Sha256SumsUploadHeaders: new(stringMap(c.Sums)),
		Sha256SumsSigUploadURL: c.Signature.URL, Sha256SumsSigUploadHeaders: new(stringMap(c.Signature)),
	}}, nil
}

// TerraformProviderVersion reads a version of a provider by its number.
// The route has answered 404 for a provider the caller cannot read.
func (s Server) TerraformProviderVersion(ctx context.Context, req api.TerraformProviderVersionRequestObject) (api.TerraformProviderVersionResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	pv, err := s.providerVersions.ByNumber(ctx, p.AccountID, req.TerraformProviderId, req.Params.Number)
	if err != nil {
		return nil, providerVersionError(err)
	}
	v, err := s.providerVersionView(ctx, p, pv)
	if err != nil {
		return nil, err
	}
	return api.TerraformProviderVersion200JSONResponse{Body: v}, nil
}

// providerVersionView is pv as the API answers it to p, with its platforms and
// the actions p holds on it.
func (s Server) providerVersionView(ctx context.Context, p kernel.Principal, pv port.ProviderVersion) (api.TerraformProviderVersion, error) {
	platforms, err := s.providerVersions.Platforms(ctx, p.AccountID, pv.ID)
	if err != nil {
		return api.TerraformProviderVersion{}, err //nolint:wrapcheck // the store names the read
	}
	return s.providerVersionWith(ctx, p, pv, platforms)
}

// providerVersionWith is pv as the API answers it to p, with platforms
// as its platforms.
func (s Server) providerVersionWith(ctx context.Context, p kernel.Principal, pv port.ProviderVersion, platforms []port.ProviderPlatform) (api.TerraformProviderVersion, error) {
	files, err := s.providerVersions.Artifacts(ctx, pv, platforms)
	if err != nil {
		return api.TerraformProviderVersion{}, err //nolint:wrapcheck // the objects name the key
	}
	artifacts := make([]api.TerraformProviderVersionArtifact, 0, len(files))
	for _, f := range files {
		// The schema's sizeBytes is an int32, so a larger file reads as its largest value.
		size := int32(min(f.Upload.Size, math.MaxInt32)) //nolint:gosec // clamped to int32 first
		artifacts = append(artifacts, api.TerraformProviderVersionArtifact{Filename: f.Name, SizeBytes: size})
	}
	docs, err := s.docsView(ctx, pv)
	if err != nil {
		return api.TerraformProviderVersion{}, err
	}
	held, err := s.authz.Actions(ctx, p, pv.Space)
	if err != nil {
		return api.TerraformProviderVersion{}, err //nolint:wrapcheck // the snapshot's read names itself
	}
	v := api.TerraformProviderVersion{
		AllowedActions: allowedOf(held, versionActions), Artifacts: artifacts,
		Id: pv.ID.String(), Number: pv.Number, Status: api.TerraformProviderVersionStatus(pv.Status),
		SigningKeyId: pv.KeyID, ProtocolVersions: slices.Clone(pv.ProtocolVersions),
		Description: pv.Description, Platforms: []api.TerraformProviderPlatform{},
		Docs:      docs,
		CreatedAt: unix(pv.CreatedAt.Unix()), UpdatedAt: unix(pv.UpdatedAt.Unix()),
		VerifiedAt: unixOf(pv.VerifiedAt), VerificationFailure: pv.VerificationFailure,
	}
	for _, pl := range platforms {
		v.Platforms = append(v.Platforms, api.TerraformProviderPlatform{Os: pl.OS, Architecture: pl.Arch})
	}
	return v, nil
}

// providerVersionViews are the versions of tp as the API answers them to p,
// oldest first, with the number of the one published last, if any.
func (s Server) providerVersionViews(ctx context.Context, p kernel.Principal, tp port.Provider) ([]api.TerraformProviderVersion, *string, error) {
	out := []api.TerraformProviderVersion{}
	if s.providerVersions == nil {
		return out, nil, nil
	}
	versions, err := s.providerVersions.Of(ctx, p.AccountID, tp.Type)
	if err != nil {
		return nil, nil, err //nolint:wrapcheck // the store names the read
	}
	for _, pv := range versions {
		v, err := s.providerVersionView(ctx, p, pv)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, v)
	}
	if latest := provider.Latest(versions); latest != "" {
		return out, &latest, nil
	}
	return out, nil, nil
}

// stringMap is the headers a signed URL's request carries, by name.
func stringMap(signed objectstore.Signed) api.StringMap {
	out := api.StringMap{Entries: make([]api.KeyValuePairType, 0, len(signed.Header))}
	for _, h := range slices.Sorted(maps.Keys(signed.Header)) {
		out.Entries = append(out.Entries, api.KeyValuePairType{Key: h, Value: signed.Header.Get(h)})
	}
	return out
}

// providerVersionError is err as the API answers it: a missing provider or
// version as 404, a number its provider has and an event its status
// refuses as 409, a documentation archive over its limit as 413, and
// anything else as it is.
func providerVersionError(err error) error {
	if d, ok := errors.AsType[*provider.Denied](err); ok {
		p := problem.Forbidden.New(fmt.Sprintf("You may not perform %s here.", d.Action))
		p.Action = string(d.Action)
		return &problem.Error{Problem: p}
	}
	if errors.Is(err, port.ErrExists) {
		//nolint:wrapcheck // a problem, answered as it is
		return problem.AlreadyExists.Error("this version number already exists for this provider")
	}
	if errors.Is(err, provider.ErrInvalidState) {
		return problem.InvalidState.Error(err.Error()) //nolint:wrapcheck // a problem, answered as it is
	}
	if _, ok := errors.AsType[*provider.Missing](err); ok {
		return problem.NotFound.Error("not found") //nolint:wrapcheck // a problem, answered as it is
	}
	if large, ok := errors.AsType[*provider.DocsTooLarge](err); ok {
		//nolint:wrapcheck // a problem, answered as it is
		return problem.PayloadTooLarge.Error(fmt.Sprintf("The documentation archive may be at most %d bytes once decoded.", large.Limit))
	}
	return err
}

// versionActions are the actions a version's allowedActions may name: the
// catalogue's that act on a version that exists. Creating a version acts
// on its provider, so the provider's list names it.
//
// ref: C373
var versionActions = []accessapi.Action{
	accessapi.ActionTerraformProviderVersionUpdate, accessapi.ActionTerraformProviderVersionDelete,
	accessapi.ActionTerraformProviderVersionPublish, accessapi.ActionTerraformProviderVersionRevoke,
	accessapi.ActionTerraformProviderVersionRegisterPlatform,
}

// allowedOf are the actions of among held, as the API names them.
func allowedOf(held, of []accessapi.Action) []api.Action {
	out := []api.Action{}
	for _, a := range of {
		if slices.Contains(held, a) {
			out = append(out, api.Action(a))
		}
	}
	return out
}

// TerraformProviderVersionRegisterPlatformV2 registers a platform of a
// version and answers the URL its archive is uploaded at, with the
// headers the upload carries. The route has answered 404 for a version
// the caller cannot read.
func (s Server) TerraformProviderVersionRegisterPlatformV2(
	ctx context.Context,
	req api.TerraformProviderVersionRegisterPlatformV2RequestObject,
) (api.TerraformProviderVersionRegisterPlatformV2ResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	id, err := versionID(req.TerraformProviderVersionId)
	if err != nil {
		return nil, err
	}
	signed, err := s.providerVersions.RegisterPlatform(ctx, p.AccountID, id, provider.PlatformInput{
		OS: req.Body.Os, Arch: req.Body.Architecture, ArchiveSHA256: req.Body.ArchiveChecksum,
		ArchiveSize: req.Body.ArchiveSize, BinarySHA256: req.Body.BinaryChecksum,
	})
	if err != nil {
		return nil, providerVersionError(err)
	}
	return api.TerraformProviderVersionRegisterPlatformV2200JSONResponse{
		Body: api.TerraformProviderVersionRegisterPlatformV2Output{
			UploadUrl: signed.URL, UploadHeaders: new(stringMap(signed)),
		},
	}, nil
}

// versionID is the version ID a path names; one that is no ULID names no
// version, as the route's subject resolution has answered it.
func versionID(id string) (kernel.ULID, error) {
	v, err := kernel.ParseULID(id)
	if err != nil {
		return kernel.ULID{}, problem.NotFound.Error("not found") //nolint:wrapcheck // a problem, answered as it is
	}
	return v, nil
}

// TerraformProviderVersionUpdate replaces a version's description.
func (s Server) TerraformProviderVersionUpdate(ctx context.Context, req api.TerraformProviderVersionUpdateRequestObject) (api.TerraformProviderVersionUpdateResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	id, err := versionID(req.TerraformProviderVersionId)
	if err != nil {
		return nil, err
	}
	pv, err := s.providerVersions.Describe(ctx, p.AccountID, id, strict.IfMatch(req.Params.IfMatch),
		describedAs(*req.Body))
	if err != nil {
		return nil, providerVersionError(err)
	}
	v, err := s.providerVersionView(ctx, p, pv)
	if err != nil {
		return nil, err
	}
	return api.TerraformProviderVersionUpdate200JSONResponse{
		Body: v, Headers: api.TerraformProviderVersionUpdate200ResponseHeaders{ETag: new(strict.ETag(pv.Version))},
	}, nil
}

// TerraformProviderVersionPatch changes the description when its merge
// patch names it and keeps it otherwise, writing the result as
// TerraformProviderVersionUpdate writes its body.
func (s Server) TerraformProviderVersionPatch(ctx context.Context, req api.TerraformProviderVersionPatchRequestObject) (api.TerraformProviderVersionPatchResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	id, err := versionID(req.TerraformProviderVersionId)
	if err != nil {
		return nil, err
	}
	var patch map[string]any
	if req.Body != nil {
		patch = *req.Body
	}
	read := func() (api.TerraformProviderVersionUpdateRequest, int64, error) {
		pv, err := s.providerVersions.Get(ctx, p.AccountID, id)
		in := api.TerraformProviderVersionUpdateRequest{}
		if pv.Description != nil {
			in.Description = *pv.Description
		}
		return in, pv.Version, err //nolint:wrapcheck // answered by providerVersionError
	}
	write := func(in api.TerraformProviderVersionUpdateRequest, expect kernel.Expect) (port.ProviderVersion, error) {
		return s.providerVersions.Describe(ctx, p.AccountID, id, expect, describedAs(in)) //nolint:wrapcheck // as above
	}
	pv, err := strict.Apply(strict.IfMatch(req.Params.IfMatch), patch, read, write)
	if err != nil {
		return nil, providerVersionError(err)
	}
	v, err := s.providerVersionView(ctx, p, pv)
	if err != nil {
		return nil, err
	}
	return api.TerraformProviderVersionPatch200JSONResponse{
		Body: v, Headers: api.TerraformProviderVersionPatch200ResponseHeaders{ETag: new(strict.ETag(pv.Version))},
	}, nil
}

// describedAs is the description an update's body sets: none for the
// empty string, which a merge patch's null leaves, since the input
// requires the member.
func describedAs(in api.TerraformProviderVersionUpdateRequest) *string {
	if in.Description == "" {
		return nil
	}
	return &in.Description
}

// TerraformProviderVersionDelete deletes a draft with its platforms and
// files and answers it as it was, deleted.
func (s Server) TerraformProviderVersionDelete(ctx context.Context, req api.TerraformProviderVersionDeleteRequestObject) (api.TerraformProviderVersionDeleteResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	id, err := versionID(req.TerraformProviderVersionId)
	if err != nil {
		return nil, err
	}
	pv, platforms, err := s.providerVersions.Delete(ctx, p.AccountID, id, strict.IfMatch(req.Params.IfMatch))
	if err != nil {
		return nil, providerVersionError(err)
	}
	v, err := s.providerVersionWith(ctx, p, pv, platforms)
	if err != nil {
		return nil, err
	}
	v.Deleted = true
	return api.TerraformProviderVersionDelete200JSONResponse{Body: v}, nil
}

// TerraformProviderVersionPublish publishes a draft whose files are all
// uploaded as declared.
func (s Server) TerraformProviderVersionPublish(
	ctx context.Context,
	req api.TerraformProviderVersionPublishRequestObject,
) (api.TerraformProviderVersionPublishResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	id, err := versionID(req.TerraformProviderVersionId)
	if err != nil {
		return nil, err
	}
	pv, err := s.providerVersions.Publish(ctx, p.AccountID, id)
	if err != nil {
		return nil, providerVersionError(err)
	}
	v, err := s.providerVersionView(ctx, p, pv)
	if err != nil {
		return nil, err
	}
	return api.TerraformProviderVersionPublish200JSONResponse{Body: v}, nil
}

// TerraformProviderVersionRevoke revokes a published version.
func (s Server) TerraformProviderVersionRevoke(ctx context.Context, req api.TerraformProviderVersionRevokeRequestObject) (api.TerraformProviderVersionRevokeResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	id, err := versionID(req.TerraformProviderVersionId)
	if err != nil {
		return nil, err
	}
	pv, err := s.providerVersions.Revoke(ctx, p.AccountID, id)
	if err != nil {
		return nil, providerVersionError(err)
	}
	v, err := s.providerVersionView(ctx, p, pv)
	if err != nil {
		return nil, err
	}
	return api.TerraformProviderVersionRevoke200JSONResponse{Body: v}, nil
}

// TerraformProviderVersionVerify verifies a version and answers it with
// the result.
func (s Server) TerraformProviderVersionVerify(ctx context.Context, req api.TerraformProviderVersionVerifyRequestObject) (api.TerraformProviderVersionVerifyResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	id, err := versionID(req.TerraformProviderVersionId)
	if err != nil {
		return nil, err
	}
	pv, err := s.providerVersions.Verify(ctx, p.AccountID, id)
	if err != nil {
		return nil, providerVersionError(err)
	}
	v, err := s.providerVersionView(ctx, p, pv)
	if err != nil {
		return nil, err
	}
	return api.TerraformProviderVersionVerify200JSONResponse{Body: v}, nil
}
