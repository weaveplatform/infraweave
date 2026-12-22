package source

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

var now = time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)

// creds is a source whose fetch credential is the integration's own
// token, or err, counting what it is asked for.
type creds struct {
	source

	err   error
	asked int
}

func (c *creds) GitCredential(_ context.Context, repo port.Repository) (port.Credential, error) {
	c.asked++
	if c.err != nil {
		return port.Credential{}, c.err
	}
	return port.Credential{Username: "own", Token: repo.Integration.Credential}, nil
}

// credentialFixture is a service over one GITLAB stack, its integration
// and a provider src.
type credentialFixture struct {
	svc   *Service
	acct  kernel.AccountID
	stack kernel.ULID
	run   kernel.ULID
	in    port.Integration
}

func newCredentialFixture(t *testing.T, src func(f *credentialFixture) port.Source) *credentialFixture {
	t.Helper()
	f := &credentialFixture{
		acct: kernel.NewAccountID(), stack: kernel.NewULID(), run: kernel.NewULID(),
		in: port.Integration{ID: kernel.NewULID(), Provider: "GITLAB", Credential: []byte("wide")},
	}
	f.svc = New(Deps{
		Stacks:       stacks{settings: settings("GITLAB", nil)},
		Providers:    map[string]port.Source{"GITLAB": src(f)},
		Integrations: integrations{in: f.in, found: true},
		Now:          func() time.Time { return now },
	})
	return f
}

// TestUnitFetchCredential checks the credential of the server's fetch:
// the integration's own, as its provider gives it; a provider that gives
// none refused with ErrNoCredential naming it; and a provider's failure
// kept.
func TestUnitFetchCredential(t *testing.T) {
	var repo port.Repository
	f := newCredentialFixture(t, func(*credentialFixture) port.Source { return &creds{} })
	in := f.in
	r := port.Repository{Namespace: "acme", Name: "infra", Integration: &in}
	c, err := f.svc.fetchCredential(t.Context(), &creds{}, r, "run x")
	if err != nil || c.Username != "own" || string(c.Token) != "wide" {
		t.Errorf("the credential = %+v, %v", c, err)
	}
	if _, err := f.svc.fetchCredential(t.Context(), source{repo: &repo}, r, "run x"); !errors.Is(err, ErrNoCredential) {
		t.Errorf("a provider that gives none = %v", err)
	}
	if _, err := f.svc.fetchCredential(t.Context(), &creds{err: errOffline}, r, "run x"); !errors.Is(err, errOffline) {
		t.Errorf("a failing provider = %v", err)
	}
}

// TestUnitReleaseWithoutObjects checks that a Service bound to no
// sources store releases a run with nothing to delete.
func TestUnitReleaseWithoutObjects(t *testing.T) {
	f := newCredentialFixture(t, func(*credentialFixture) port.Source { return &creds{} })
	if err := f.svc.Release(t.Context(), f.acct, f.run); err != nil {
		t.Errorf("Release = %v", err)
	}
}
