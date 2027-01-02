package workspace

import (
	"errors"
	"slices"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/state/core/model"
	"github.com/weaveplatform/infraweave/internal/state/statetest"
)

// workspacesOver is a workspace service over f.
func workspacesOver(f statetest.Fixture) *Service {
	return New(Deps{Store: f.Store, Stacks: f.Store, Authz: f.Authorizer})
}

// TestUnitWorkspaceSpaceOf checks that a workspace resolves to its
// stack's space, and that one the account lacks, no workspace ID, or a
// workspace whose stack is gone is accessapi.ErrNoSubject.
func TestUnitWorkspaceSpaceOf(t *testing.T) {
	f := statetest.NewFixture()
	if got, err := workspacesOver(f).SpaceOf(t.Context(), f.Stack.Account, f.Blue.String()); err != nil ||
		got != f.Stack.Space {
		t.Errorf("SpaceOf = %s, %v, want %s", got, err, f.Stack.Space)
	}
	orphan := kernel.NewULID()
	f.Store.Named[orphan] = model.Target{Account: f.Stack.Account, Stack: kernel.NewULID()}
	for _, tc := range []struct {
		acct kernel.AccountID
		raw  string
	}{
		{f.Stack.Account, kernel.NewULID().String()},
		{f.Stack.Account, "not-an-id"},
		{kernel.NewAccountID(), f.Blue.String()},
		{f.Stack.Account, orphan.String()},
	} {
		if _, err := workspacesOver(f).SpaceOf(t.Context(), tc.acct, tc.raw); !errors.Is(err,
			accessapi.ErrNoSubject) {
			t.Errorf("SpaceOf(%q) = %v", tc.raw, err)
		}
	}
	for _, method := range []string{"WorkspaceByID", "Get"} {
		f.Store.FailMethod = method
		if _, err := workspacesOver(f).SpaceOf(t.Context(), f.Stack.Account, f.Blue.String()); !errors.Is(err,
			statetest.ErrDown) {
			t.Errorf("SpaceOf with %s failing = %v", method, err)
		}
	}
}

// TestUnitSearchWorkspaces checks that a search and a suggestion read the
// workspaces of the caller's account's stacks in the spaces it may read,
// as SPACE_READ reaches them, and that a suggestion lists the values of
// name and stack alone of the fields it asks for.
//
// ref: decision 0010 § "Rollback, searches and retention"
func TestUnitSearchWorkspaces(t *testing.T) {
	f := statetest.NewFixture()
	p := f.User("dave")
	res, err := workspacesOver(f).SearchWorkspaces(t.Context(), p, search.Input{FullText: "g"})
	if err != nil || len(res.Edges) != 3 || f.Authorizer.Asked != accessapi.ActionSpaceRead ||
		f.Store.Searched.Account != f.Stack.Account ||
		!slices.Equal(f.Store.Searched.Scope.Reachable, []kernel.ULID{f.Stack.Space}) ||
		len(f.Store.Searched.Scope.Stacks) != 1 || f.Store.Searched.Scope.Stacks[0] != f.Stack ||
		f.Store.Searched.In.(search.Input).FullText != "g" {
		t.Errorf("SearchWorkspaces = %d edges, %v, over %+v", len(res.Edges), err, f.Store.Searched)
	}

	for _, tc := range []struct {
		asked, want []string
	}{
		{nil, []string{"name", "stack"}},
		{[]string{"isLocked"}, []string{}},
		{[]string{"stack", "isLocked", "other"}, []string{"stack"}},
	} {
		got, err := workspacesOver(f).SuggestWorkspaces(t.Context(), p, search.SuggestionsInput{Fields: tc.asked})
		in, _ := f.Store.Searched.In.(search.SuggestionsInput)
		if err != nil || got.Count != 1 || in.Fields == nil || !slices.Equal(in.Fields, tc.want) {
			t.Errorf("SuggestWorkspaces(%v) = %+v, %v, listing %v", tc.asked, got, err, in.Fields)
		}
	}

	f.Authorizer.Err = statetest.ErrDown
	if _, err := workspacesOver(f).SearchWorkspaces(t.Context(), p, search.Input{}); !errors.Is(err, statetest.ErrDown) {
		t.Errorf("a search the snapshot fails = %v", err)
	}
	if _, err := workspacesOver(f).SuggestWorkspaces(t.Context(), p, search.SuggestionsInput{}); !errors.Is(err,
		statetest.ErrDown) {
		t.Errorf("a suggestion the snapshot fails = %v", err)
	}
	f.Authorizer.Err, f.Store.FailMethod = nil, "InSpaces"
	if _, err := workspacesOver(f).SearchWorkspaces(t.Context(), p, search.Input{}); !errors.Is(err, statetest.ErrDown) {
		t.Errorf("a search the stacks fail = %v", err)
	}
}
