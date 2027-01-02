package registryhttp_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// faults counts the calls an operation makes of its dependencies and
// fails the one numbered at, from 1; none when at is 0.
type faults struct{ at, calls int }

func (f *faults) call() error {
	f.calls++
	if f.calls == f.at {
		return errDown
	}
	return nil
}

// sweep runs each operation once with every dependency answering, then
// once for each dependency call it made with that call failing, and
// requires the failure as the operation's answer. A failure the
// operation swallows would answer 200 for a write that did not happen,
// or a view missing what could not be read. build sets an operation up
// over f and returns it; the setup's own calls neither count nor fail.
func sweep(t *testing.T, operations map[string]func(t *testing.T, f *faults) func() error) {
	t.Helper()
	for name, build := range operations {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			clean := &faults{}
			op := build(t, clean)
			clean.calls = 0
			if err := op(); err != nil {
				t.Fatalf("with every dependency answering = %v", err)
			}
			if clean.calls == 0 {
				t.Fatal("the operation reached no dependency")
			}
			for at := 1; at <= clean.calls; at++ {
				f := &faults{}
				op := build(t, f)
				f.calls, f.at = 0, at
				if err := op(); !errors.Is(err, errDown) {
					t.Errorf("with dependency call %d of %d failing = %v, want its failure", at, clean.calls, err)
				}
			}
		})
	}
}

// faultyAccess is the top space and team, every action granted in each,
// counting each call in f.
type faultyAccess struct {
	accessapi.Spaces
	accessapi.Authorizer

	top, team kernel.ULID
	f         *faults
}

func (a *faultyAccess) Hold(context.Context, kernel.AccountID, kernel.ULID) error { return a.f.call() }

func (a *faultyAccess) Find(_ context.Context, _ kernel.AccountID, slug string) (kernel.ULID, error) {
	if err := a.f.call(); err != nil {
		return kernel.ULID{}, err
	}
	if slug != "team" {
		return kernel.ULID{}, accessapi.ErrNoSpace
	}
	return a.team, nil
}

func (a *faultyAccess) Slugs(context.Context, kernel.AccountID) (map[kernel.ULID]string, error) {
	return map[kernel.ULID]string{a.top: "root", a.team: "team"}, a.f.call()
}

func (a *faultyAccess) Tree(context.Context, kernel.AccountID) ([]accessapi.SpaceNode, error) {
	return []accessapi.SpaceNode{
		{ID: a.top, Slug: "root", Name: "Root"}, {ID: a.team, Slug: "team", Name: "Team", Parent: a.top},
	}, a.f.call()
}

func (a *faultyAccess) Authorize(context.Context, kernel.Principal, accessapi.Action, kernel.ULID) (bool, error) {
	return true, a.f.call()
}

func (a *faultyAccess) Reachable(context.Context, kernel.Principal, accessapi.Action) ([]kernel.ULID, error) {
	return []kernel.ULID{a.top, a.team}, a.f.call()
}

func (a *faultyAccess) Holds(context.Context, kernel.Principal, accessapi.Action) (bool, error) {
	return true, a.f.call()
}

func (a *faultyAccess) Actions(context.Context, kernel.Principal, kernel.ULID) ([]accessapi.Action, error) {
	return []accessapi.Action{accessapi.ActionSpaceRead, accessapi.ActionTerraformProviderVersionPublish}, a.f.call()
}

// faultyAccounts names the account dev, and every other one acme.
type faultyAccounts struct {
	dev kernel.AccountID
	org kernel.OrganizationID
	f   *faults
}

func (a *faultyAccounts) Slug(_ context.Context, id kernel.AccountID) (string, error) {
	if id == a.dev {
		return "dev", a.f.call()
	}
	return "acme", a.f.call()
}

func (a *faultyAccounts) Find(_ context.Context, slug string) (accessapi.OwnerAccount, error) {
	if err := a.f.call(); err != nil {
		return accessapi.OwnerAccount{}, err
	}
	if slug != "dev" {
		return accessapi.OwnerAccount{}, accessapi.ErrNoAccount
	}
	return accessapi.OwnerAccount{ID: a.dev, Organization: a.org}, nil
}

// refusedAt reports whether err refuses the request at exactly pointers.
func refusedAt(err error, pointers ...string) bool {
	inv, ok := errors.AsType[*kernel.Invalid](err)
	if !ok {
		return false
	}
	got := make([]string, 0, len(inv.Errors))
	for _, e := range inv.Errors {
		got = append(got, e.Pointer)
	}
	return slices.Equal(got, pointers)
}
