package authn

import (
	"context"
	"fmt"
	"strings"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/federation"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/token"
)

// FederationTrust is the iss, aud and sub of the OIDC federation tokens of
// the runs r names, as FederationToken renders them: the account's
// audience, and the subject its template renders for the caller, its
// space's ancestry, the run type and the scope. A template that names
// {runId} renders a subject per run, which nothing can trust ahead of the
// run, so it is accessapi.ErrRunSubject; a space the account lacks is the
// store's port.ErrNotFound.
//
// ref: decision 0006 § "OIDC federation token"
func (s *Service) FederationTrust(ctx context.Context, r accessapi.FederationTrustRequest) (accessapi.FederationTrust, error) {
	if s.d.Federation == nil || s.d.Subjects == nil {
		return accessapi.FederationTrust{}, errNoFederation
	}
	if r.Account.IsZero() || r.Space.IsZero() || r.Caller == "" {
		return accessapi.FederationTrust{}, fmt.Errorf("%w: %+v", token.ErrRequest, r)
	}
	subject, err := s.d.Subjects.FederationSubject(ctx, r.Account, r.Space)
	if err != nil {
		return accessapi.FederationTrust{}, fmt.Errorf("federation trust of %s %s: %w", r.CallerType, r.Caller, err)
	}
	if len(subject.Spaces) == 0 {
		return accessapi.FederationTrust{}, fmt.Errorf("%w: no ancestry of space %s", token.ErrRequest, r.Space)
	}
	if strings.Contains(subject.Template, "{runId}") {
		return accessapi.FederationTrust{}, accessapi.ErrRunSubject
	}
	sub, err := federation.RenderSubject(subject.Template, federation.Caller{
		SpaceID:   subject.Spaces[len(subject.Spaces)-1],
		SpacePath: federation.SpacePath(subject.Spaces),
		Type:      r.CallerType,
		ID:        r.Caller,
		RunType:   string(r.RunType),
		Scope:     r.Scope,
	})
	if err != nil {
		return accessapi.FederationTrust{}, fmt.Errorf("%w: federation trust of %s %s: %w", token.ErrRequest, r.CallerType, r.Caller, err)
	}
	return accessapi.FederationTrust{
		Issuer:   s.d.FederationIssuer,
		Audience: federation.Audience(s.d.FederationAudience, s.d.FederationIssuer, subject.Account),
		Subject:  sub,
	}, nil
}
