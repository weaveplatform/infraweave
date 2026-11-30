package authn_test

import (
	"errors"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/authn"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/token"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// TestUnitFederationTrust checks that a trust renders the iss, aud and
// sub a federation token of the runs it names carries, and that a
// template naming each run, a missing signer, an incomplete request, an
// unknown space, a space without ancestry and a template that fails to
// render are each refused.
func TestUnitFederationTrust(t *testing.T) {
	ctx := t.Context()
	sub := &subjects{subject: port.FederationSubject{Account: "acme", Spaces: []string{"acme", "legacy"}}}
	f := newWorld(t).f
	s := authn.New(authn.Deps{
		Sessions: f, Tokens: f, Accounts: f, Federation: &signer{}, Subjects: sub,
		FederationIssuer: "https://infraweave.example.com",
	})
	req := accessapi.FederationTrustRequest{
		Account: kernel.NewAccountID(), CallerType: accessapi.FederationStack, Caller: "infra",
		Space: kernel.NewULID(), RunType: kernel.RunTypeProposed, Scope: "read",
	}
	got, err := s.FederationTrust(ctx, req)
	if err != nil || got != (accessapi.FederationTrust{
		Issuer: "https://infraweave.example.com", Audience: "infraweave.example.com/acme",
		Subject: "space:legacy:stack:infra:run_type:PROPOSED:scope:read",
	}) {
		t.Fatalf("trust = %+v, %v", got, err)
	}

	sub.subject.Template = "{spaceId}/{runId}"
	if _, err := s.FederationTrust(ctx, req); !errors.Is(err, accessapi.ErrRunSubject) {
		t.Errorf("a run's subject = %v", err)
	}
	sub.subject.Template = "{unknown}"
	if _, err := s.FederationTrust(ctx, req); !errors.Is(err, token.ErrRequest) {
		t.Errorf("an unrenderable template = %v", err)
	}
	sub.subject.Template, sub.subject.Spaces = "", nil
	if _, err := s.FederationTrust(ctx, req); !errors.Is(err, token.ErrRequest) {
		t.Errorf("no ancestry = %v", err)
	}
	sub.err = port.ErrNotFound
	if _, err := s.FederationTrust(ctx, req); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("an unknown space = %v", err)
	}
	noCaller := req
	noCaller.Caller = ""
	if _, err := s.FederationTrust(ctx, noCaller); !errors.Is(err, token.ErrRequest) {
		t.Errorf("no caller = %v", err)
	}
	if _, err := newWorld(t).s.FederationTrust(ctx, req); err == nil {
		t.Error("a service with no signer rendered a trust")
	}
}
