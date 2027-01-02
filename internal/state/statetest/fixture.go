package statetest

import (
	"context"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/state/core/model"
)

// Authorizer is an Authorizer that answers spaces, or err, recording the
// action it was asked.
type Authorizer struct {
	Spaces []kernel.ULID
	Err    error
	Asked  accessapi.Action
}

func (r *Authorizer) Reachable(_ context.Context, _ kernel.Principal, action accessapi.Action) ([]kernel.ULID, error) {
	r.Asked = action
	return r.Spaces, r.Err
}

// Fixture is a store with Stack, in a space Authorizer answers: its Default
// workspace is held by two planning runs that alice and bob triggered, its
// workspace Blue is free and its workspace Green is held by an applying run
// carol triggered.
type Fixture struct {
	Store                *Store
	Authorizer           *Authorizer
	Stack                stacksapi.Stack
	Default, Blue, Green kernel.ULID
}

// NewFixture returns a fixture of a fresh store.
func NewFixture() Fixture {
	m, r := NewStore(), &Authorizer{}
	f := Fixture{
		Store: m, Authorizer: r,
		Stack: stacksapi.Stack{
			ID: kernel.NewULID(), Account: kernel.NewAccountID(), Slug: "app", Space: kernel.NewULID(),
		},
		Default: kernel.NewULID(), Blue: kernel.NewULID(), Green: kernel.NewULID(),
	}
	r.Spaces = []kernel.ULID{f.Stack.Space}
	m.Stacks = []stacksapi.Stack{f.Stack, {
		ID: kernel.NewULID(), Account: f.Stack.Account, Slug: "hidden", Space: kernel.NewULID(),
	}}
	for id, name := range map[kernel.ULID]string{f.Default: "", f.Blue: "blue", f.Green: "green"} {
		t := f.Target(name)
		m.Named[id], m.Workspaces[t] = t, true
	}
	planA, planB := LockOf("a", model.Shared, kernel.NewULID()), LockOf("b", model.Shared, kernel.NewULID())
	planA.TriggeredBy, planB.TriggeredBy = "alice", "bob"
	apply := LockOf("x", model.Exclusive, kernel.NewULID())
	apply.TriggeredBy = "carol"
	m.Held[f.Target("")] = []model.Lock{planA, planB}
	m.Held[f.Target("green")] = []model.Lock{apply}
	return f
}

func (f Fixture) Target(name string) model.Target {
	return model.Target{Account: f.Stack.Account, Stack: f.Stack.ID, Workspace: name}
}

// User is a member of the fixture's account who acts as login.
func (f Fixture) User(login string) kernel.Principal {
	return kernel.Principal{
		Kind: kernel.PrincipalUser, AccountID: f.Stack.Account, ActorID: kernel.NewULID(), Login: login, Source: "oidc", Identity: login,
	}
}
