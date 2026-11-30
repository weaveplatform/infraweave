package http

import (
	"context"
	"errors"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/scim"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
)

// ScimSettings answers the SCIM client of the organization's sign-in
// provider, without its secret.
func (s Server) ScimSettings(ctx context.Context, _ api.ScimSettingsRequestObject) (api.ScimSettingsResponseObject, error) {
	by, err := orgActor(ctx)
	if err != nil {
		return nil, err
	}
	st, err := s.scim.Get(ctx, by)
	if err != nil {
		return nil, scimError(err)
	}
	return api.ScimSettings200JSONResponse{Body: scimClientView(st)}, nil
}

// CreateOauthClientForSCIM creates the SCIM client of the organization's
// sign-in provider and answers its secret, once.
func (s Server) CreateOauthClientForSCIM(ctx context.Context, _ api.CreateOauthClientForSCIMRequestObject) (api.CreateOauthClientForSCIMResponseObject, error) {
	by, err := orgActor(ctx)
	if err != nil {
		return nil, err
	}
	st, err := s.scim.Create(ctx, by)
	if err != nil {
		return nil, scimError(err)
	}
	return api.CreateOauthClientForSCIM201JSONResponse{Body: scimClientView(st)}, nil
}

// ResetOauthClientForSCIM replaces the SCIM client's credentials and
// answers its new secret, once.
func (s Server) ResetOauthClientForSCIM(ctx context.Context, _ api.ResetOauthClientForSCIMRequestObject) (api.ResetOauthClientForSCIMResponseObject, error) {
	by, err := orgActor(ctx)
	if err != nil {
		return nil, err
	}
	st, err := s.scim.Reset(ctx, by)
	if err != nil {
		return nil, scimError(err)
	}
	return api.ResetOauthClientForSCIM200JSONResponse{Body: scimClientView(st)}, nil
}

// DeleteOauthClientForSCIM deletes the SCIM client and answers true.
func (s Server) DeleteOauthClientForSCIM(ctx context.Context, _ api.DeleteOauthClientForSCIMRequestObject) (api.DeleteOauthClientForSCIMResponseObject, error) {
	by, err := orgActor(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.scim.Delete(ctx, by); err != nil {
		return nil, scimError(err)
	}
	return api.DeleteOauthClientForSCIM200JSONResponse{Body: true}, nil
}

// scimError is err as the SCIM settings operations answer it: 422 when
// the organization has no enabled OIDC or SAML provider to provision, 409
// when the provider has a client, 404 when it has none.
func scimError(err error) error {
	switch {
	case errors.Is(err, scim.ErrNoProvider):
		//nolint:wrapcheck // a problem, answered as it is
		return problem.ValidationFailed.Error(
			"SCIM provisioning needs an enabled default SAML or OIDC provider; the organization has neither.")
	case errors.Is(err, scim.ErrExists):
		//nolint:wrapcheck // a problem, answered as it is
		return problem.AlreadyExists.Error(
			"The identity provider has a SCIM client; reset it for new credentials, or delete it first.")
	case errors.Is(err, port.ErrNotFound):
		return problem.NotFound.Error("The identity provider has no SCIM client.") //nolint:wrapcheck // as above
	}
	return providerError(err, "")
}

// scimClientView is st as the tag answers it, its secret null but when
// it is just made.
func scimClientView(st scim.Settings) api.ScimOauthClient {
	out := api.ScimOauthClient{
		ClientID: st.Client.ID.String(), ConnnectorBaseURL: st.ConnectorBaseURL,
		AccessTokenEndpoint: st.AccessTokenEndpoint,
	}
	if st.Secret != "" {
		out.ClientSecret = &st.Secret
	}
	return out
}
