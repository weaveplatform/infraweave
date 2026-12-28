package api

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// TestUnitRecheck checks that a recheck answers the principal and expiry of
// the credential as it is now, and refuses a request that lacks either check.
func TestUnitRecheck(t *testing.T) {
	who := kernel.Principal{Kind: kernel.PrincipalAPIKey, ActorID: kernel.NewULID()}
	until := time.Unix(1_800_000_000, 0)
	down := errors.New("down")
	alive := func(context.Context) (kernel.Principal, time.Time, error) { return who, until, nil }
	for name, c := range map[string]struct {
		again  Reauthenticate
		decide Redecide
		want   error
		known  bool
	}{
		"no credential check": {decide: func(context.Context, kernel.Principal) error { return nil }, want: ErrCredentialEnded},
		"a revoked credential": {again: func(context.Context) (kernel.Principal, time.Time, error) {
			return kernel.Principal{}, time.Time{}, ErrCredentialEnded
		}, want: ErrCredentialEnded},
		"no decision":        {again: alive, want: ErrNotAllowed, known: true},
		"a refused decision": {again: alive, decide: func(context.Context, kernel.Principal) error { return ErrNotAllowed }, want: ErrNotAllowed, known: true},
		"a failed decision":  {again: alive, decide: func(context.Context, kernel.Principal) error { return down }, want: down, known: true},
		"an allowed one":     {again: alive, decide: func(context.Context, kernel.Principal) error { return nil }, known: true},
	} {
		ctx := t.Context()
		if c.again != nil {
			ctx = WithReauthenticate(ctx, c.again)
		}
		if c.decide != nil {
			ctx = WithRedecide(ctx, c.decide)
		}
		p, expires, err := Recheck(ctx)
		if !errors.Is(err, c.want) || (p.ActorID == who.ActorID) != c.known || expires.Equal(until) != c.known {
			t.Errorf("%s: %+v until %s, %v; want %v", name, p, expires, err, c.want)
		}
	}
}
