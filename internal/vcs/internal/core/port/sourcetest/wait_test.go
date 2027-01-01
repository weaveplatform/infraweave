package sourcetest

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// limitedKeeper keeps the contract, refusing every call before reset.
type limitedKeeper struct {
	keeper
	reset time.Time
}

func (k limitedKeeper) limit() error {
	if time.Now().Before(k.reset) {
		return &port.RateLimited{Reset: k.reset}
	}
	return nil
}

func (k limitedKeeper) ResolveRef(ctx context.Context, r port.Repository, ref string) (vcsapi.Commit, error) {
	if err := k.limit(); err != nil {
		return vcsapi.Commit{}, err
	}
	return k.keeper.ResolveRef(ctx, r, ref)
}

func (k limitedKeeper) ResolveTag(_ context.Context, _ port.Repository, head string) (vcsapi.Commit, error) {
	if err := k.limit(); err != nil {
		return vcsapi.Commit{}, err
	}
	if head == repo.TagObject {
		head = repo.Tagged
	}
	return vcsapi.Commit{Hash: head, Message: "m"}, nil
}

func TestUnitRunWaitsOutARateLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		began := time.Now()
		Run(t, limitedKeeper{reset: began.Add(time.Minute)}, repo)
		if waited := time.Since(began); waited != time.Minute {
			t.Fatalf("the contract waited %s for a reset a minute away", waited)
		}
	})
}

func TestUnitARateLimitIsReportedWhenNotWaitedOut(t *testing.T) {
	for name, c := range map[string]struct {
		reset  time.Duration
		cancel bool
	}{
		"a distant reset":   {reset: time.Hour},
		"a cancelled check": {reset: time.Minute, cancel: true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				began := time.Now()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if c.cancel {
					cancel()
				}
				tags, ok := waiting(limitedKeeper{reset: began.Add(c.reset)}).(port.TagResolver)
				if !ok {
					t.Fatal("waiting hid the tag resolver")
				}
				_, err := tags.ResolveTag(ctx, repo.Repo, repo.TagObject)
				if _, limited := errors.AsType[*port.RateLimited](err); !limited || time.Since(began) != 0 {
					t.Fatalf("ResolveTag = %v after %s", err, time.Since(began))
				}
			})
		})
	}
}

// brokenTags keeps the contract but for the heads a tag push delivers.
type brokenTags struct{ keeper }

func (brokenTags) ResolveTag(context.Context, port.Repository, string) (vcsapi.Commit, error) {
	return vcsapi.Commit{}, port.ErrNotFound
}

func TestUnitCheckRefusesAnUnresolvedTagHead(t *testing.T) {
	if err := Check(t.Context(), brokenTags{}, repo); !errors.Is(err, ErrContract) {
		t.Fatalf("Check = %v", err)
	}
}
