package http

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/sso"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
)

// SamlSettings answers the settings of the organization's default SAML
// provider.
func (s Server) SamlSettings(ctx context.Context, _ api.SamlSettingsRequestObject) (api.SamlSettingsResponseObject, error) {
	by, err := orgActor(ctx)
	if err != nil {
		return nil, err
	}
	p, err := s.providers.SAMLSettings(ctx, by)
	if err != nil {
		return nil, ssoError(err, sso.SAML)
	}
	return api.SamlSettings200JSONResponse{Body: samlSettingsView(p)}, nil
}

// SamlCreate creates the organization's default SAML provider, disabled.
func (s Server) SamlCreate(ctx context.Context, req api.SamlCreateRequestObject) (api.SamlCreateResponseObject, error) {
	by, err := orgActor(ctx)
	if err != nil {
		return nil, err
	}
	p, err := s.providers.CreateSAML(ctx, by, sso.SAMLInput{
		Metadata: req.Body.Metadata, Dynamic: req.Body.Dynamic,
		NameIDFormat: (*string)(req.Body.NameIDFormat), ClaimMapping: claimMappingInput(req.Body.ClaimMapping),
	})
	if err != nil {
		return nil, ssoError(err, sso.SAML)
	}
	return api.SamlCreate201JSONResponse{Body: samlSettingsView(p)}, nil
}

// SamlUpdate replaces the claim mapping of the organization's default SAML
// provider.
func (s Server) SamlUpdate(ctx context.Context, req api.SamlUpdateRequestObject) (api.SamlUpdateResponseObject, error) {
	by, err := orgActor(ctx)
	if err != nil {
		return nil, err
	}
	p, err := s.providers.UpdateSAML(ctx, by, claimMappingInput(req.Body.ClaimMapping))
	if err != nil {
		return nil, ssoError(err, sso.SAML)
	}
	return api.SamlUpdate200JSONResponse{Body: samlSettingsView(p)}, nil
}

// SamlDelete deletes the organization's default SAML provider and answers
// its settings as they were.
func (s Server) SamlDelete(ctx context.Context, _ api.SamlDeleteRequestObject) (api.SamlDeleteResponseObject, error) {
	by, err := orgActor(ctx)
	if err != nil {
		return nil, err
	}
	p, err := s.providers.DeleteSAML(ctx, by)
	if err != nil {
		return nil, ssoError(err, sso.SAML)
	}
	return api.SamlDelete200JSONResponse{Body: samlSettingsView(p)}, nil
}

// samlSettingsView is p, a SAML provider, as the SSO tag answers it: the
// metadata it was given, XML or URL, the other null, its admin login null
// until a sign-in enabled it, and never its signing key.
func samlSettingsView(p sso.Provider) api.SAMLSettings {
	out := api.SAMLSettings{
		NameIDFormat: api.SAMLNameIDFormat(p.Settings.NameIDFormat),
		ClaimMapping: api.ClaimMapping{Entries: make([]api.ClaimMappingEntry, 0, len(p.Settings.ClaimMapping))},
	}
	for _, e := range p.Settings.ClaimMapping {
		out.ClaimMapping.Entries = append(out.ClaimMapping.Entries, api.ClaimMappingEntry{Name: e.Name, Value: e.Value})
	}
	if p.Settings.IDPMetadataURL != "" {
		out.IdpMetadataURL = &p.Settings.IDPMetadataURL
	} else {
		out.IdpMetadata = &p.Settings.IDPMetadata
	}
	if p.AdminLogin != "" {
		out.AdminLogin = &p.AdminLogin
	}
	return out
}
