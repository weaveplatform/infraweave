package http

import (
	"context"
	"errors"
	"fmt"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/mfa"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/orgadmin"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/organization"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
)

// EnforceMFA answers whether the caller's organization enforces MFA.
//
//nolint:revive // the generated interface names it
func (s Server) EnforceMFA(ctx context.Context, _ api.EnforceMFARequestObject) (api.EnforceMFAResponseObject, error) {
	by, err := orgActor(ctx)
	if err != nil {
		return nil, err
	}
	on, err := s.mfa.Enforced(ctx, by)
	if err != nil {
		return nil, mfaError(err)
	}
	return api.EnforceMFA200JSONResponse{Body: on}, nil
}

// AccountToggleEnforcingMFA flips the caller's organization's MFA
// enforcement and answers the new value.
//
//nolint:revive // the generated interface names it
func (s Server) AccountToggleEnforcingMFA(ctx context.Context, _ api.AccountToggleEnforcingMFARequestObject) (api.AccountToggleEnforcingMFAResponseObject, error) {
	by, err := orgActor(ctx)
	if err != nil {
		return nil, err
	}
	on, err := s.mfa.Toggle(ctx, by)
	if err != nil {
		return nil, mfaError(err)
	}
	return api.AccountToggleEnforcingMFA200JSONResponse{Body: on}, nil
}

// SecurityKeys lists the security keys the caller may see.
func (s Server) SecurityKeys(ctx context.Context, _ api.SecurityKeysRequestObject) (api.SecurityKeysResponseObject, error) {
	by, err := orgActor(ctx)
	if err != nil {
		return nil, err
	}
	keys, err := s.mfa.Keys(ctx, by)
	if err != nil {
		return nil, mfaError(err)
	}
	return api.SecurityKeys200JSONResponse{Body: keyViews(by.Principal, keys)}, nil
}

// SecurityKeyDelete deletes a security key the caller may delete.
func (s Server) SecurityKeyDelete(ctx context.Context, req api.SecurityKeyDeleteRequestObject) (api.SecurityKeyDeleteResponseObject, error) {
	by, err := orgActor(ctx)
	if err != nil {
		return nil, err
	}
	k, err := s.mfa.Delete(ctx, by, req.SecurityKeyId)
	if err != nil {
		return nil, mfaError(err)
	}
	return api.SecurityKeyDelete200JSONResponse{Body: keyView(by.Principal, k)}, nil
}

// UserSecurityKeyDeleteAll deletes the caller's own security keys and
// answers them.
func (s Server) UserSecurityKeyDeleteAll(ctx context.Context, _ api.UserSecurityKeyDeleteAllRequestObject) (api.UserSecurityKeyDeleteAllResponseObject, error) {
	by, err := orgActor(ctx)
	if err != nil {
		return nil, err
	}
	keys, err := s.mfa.DeleteAll(ctx, by)
	if err != nil {
		return nil, mfaError(err)
	}
	return api.UserSecurityKeyDeleteAll200JSONResponse{Body: keyViews(by.Principal, keys)}, nil
}

// mfaError is err of an MFA or security key operation as the problem it
// answers: 403 naming ORGANIZATION_ADMIN for a member without the role,
// 403 naming the re-authentication a member's change of enforcement needs,
// 403 for a caller that is no member, 404 for a key the caller may not
// see, 422 validation-failed for an enforcement without single sign-on or
// security keys or a member's last key under it, and err itself otherwise.
func mfaError(err error) error {
	switch {
	case errors.Is(err, orgadmin.ErrForbidden):
		p := problem.Forbidden.New(fmt.Sprintf(
			"MFA enforcement needs %s, which only the organization role organization-admin holds.",
			accessapi.ActionOrganizationAdmin,
		))
		p.Action = string(accessapi.ActionOrganizationAdmin)
		return &problem.Error{Problem: p}
	case errors.Is(err, mfa.ErrReauthenticate):
		//nolint:wrapcheck // a problem, answered as it is
		return problem.Forbidden.Error(fmt.Sprintf(
			"Changing MFA enforcement needs a re-authentication through an identity provider within the last %d minutes.",
			int(mfa.ReauthenticationTTL/time.Minute)))
	case errors.Is(err, mfa.ErrNoMember):
		//nolint:wrapcheck // as above
		return problem.Forbidden.Error("Security keys belong to members, and the caller is no member.")
	case errors.Is(err, port.ErrNotFound):
		return problem.NotFound.Error("No such security key.") //nolint:wrapcheck // as above
	case errors.Is(err, mfa.ErrNoSSO):
		//nolint:wrapcheck // as above
		return problem.ValidationFailed.Error(
			"Enforcing MFA needs an enabled OIDC or SAML identity provider in the organization.")
	case errors.Is(err, mfa.ErrNoRelyingParty):
		return problem.ValidationFailed.Error("Enforcing MFA needs security keys. " + noRelyingParty) //nolint:wrapcheck // as above
	case errors.Is(err, mfa.ErrLastKey):
		//nolint:wrapcheck // as above
		return problem.ValidationFailed.Error(
			"The organization enforces MFA, so a member keeps at least one security key.")
	}
	return err
}

// keyViews are keys as the caller p sees them.
func keyViews(p kernel.Principal, keys []mfa.Key) []api.SecurityKey {
	out := make([]api.SecurityKey, 0, len(keys))
	for _, k := range keys {
		out = append(out, keyView(p, k))
	}
	return out
}

// keyView is k as the caller p sees it: its owner is its member's login,
// and currentOwner whether p is that member.
func keyView(p kernel.Principal, k mfa.Key) api.SecurityKey {
	return api.SecurityKey{
		Id: k.ID.String(), Name: k.Name, Owner: k.Owner,
		CurrentOwner: !p.MemberID.IsZero() && p.MemberID == k.MemberID,
		CreatedAt:    int32(k.CreatedAt.Unix()), //nolint:gosec // the reference's int32 seconds
	}
}

// organizationPatch reads organizationUpdate's merge patch: a name, and
// each session limit in seconds, null for the installation's. The schema
// admits only these members, with their types, before the handler.
func organizationPatch(patch map[string]any) (orgadmin.Update, error) {
	var u orgadmin.Update
	if v, ok := patch["name"]; ok {
		name, _ := v.(string)
		u.Name = &name
	}
	for field, l := range map[string]*orgadmin.SessionLimit{
		"sessionMaxAge": &u.SessionMaxAge, "sessionIdleTimeout": &u.SessionIdle,
	} {
		v, ok := patch[field]
		if !ok {
			continue
		}
		l.Set = true
		if v == nil {
			continue
		}
		n, ok := v.(float64)
		if !ok || n != float64(int64(n)) {
			return orgadmin.Update{}, &organization.FieldError{Field: field, Reason: "is not a whole number of seconds"}
		}
		if n <= 0 {
			return orgadmin.Update{}, &organization.FieldError{Field: field, Reason: "is not a positive number of seconds"}
		}
		l.Value = time.Duration(n) * time.Second
	}
	return u, nil
}
