package source

import (
	"context"
	"errors"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

type identityGuard struct {
	Identities
	err   error
	calls int
}

func (g *identityGuard) Check(context.Context, kernel.AccountID, kernel.ULID, string, string) error {
	g.calls++
	return g.err
}

func TestUnitKnownUnavailableDoesNotReachProvider(t *testing.T) {
	for _, state := range []string{"suspended", "deleted", "removed"} {
		t.Run(state, func(t *testing.T) {
			var reached port.Repository
			c := &creds{source: source{repo: &reached}}
			f := newCredentialFixture(t, func(*credentialFixture) port.Source { return c })
			a := &archiver{}
			f.svc.archiver, f.svc.objects = a, newStore()
			refusal := &kernel.Invalid{Detail: "The GitHub App installation on acme is " + state + "."}
			guard := &identityGuard{err: refusal}
			f.svc.identities = guard
			if _, err := f.svc.Resolve(t.Context(), f.acct, f.stack, "main"); !errors.Is(err, refusal) {
				t.Fatal(err)
			}
			if _, err := (Runs{f.svc}).Source(t.Context(), f.acct, f.stack, f.run,
				runsapi.SourceRequest{Commit: "abc", MaxSize: 1 << 20}); !errors.Is(err, refusal) {
				t.Fatal(err)
			}
			if _, err := f.svc.PreparePush(
				t.Context(),
				f.acct,
				f.in.ID,
				"GITLAB",
				vcsapi.Event{Repository: vcsapi.Repository{Namespace: "acme", Name: "infra"}},
			); !errors.Is(
				err,
				refusal,
			) {
				t.Fatal(err)
			}
			if c.asked != 0 || len(a.fetches) != 0 || reached.Integration != nil || guard.calls != 3 {
				t.Fatal("known unavailable source performed outbound work", c.asked, a.fetches, reached, guard.calls)
			}
		})
	}
}
