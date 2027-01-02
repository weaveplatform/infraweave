package workspace

import (
	"context"
	"errors"
	"fmt"
	"slices"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/state/core/model"
)

// ErrNotFound reports a workspace the caller's account lacks.
var ErrNotFound = errors.New("state: no such Tofu workspace")

// suggested are the fields of Fields whose values a suggestion lists.
var suggested = []string{"name", "stack"}

// SearchWorkspaces reads a page of the workspaces of p's account's
// stacks in the spaces p may read, which the query leaves the others out
// of, by Fields, in name order unless the input names one.
//
// ref: decision 0010 § "Rollback, searches and retention"
func (s *Service) SearchWorkspaces(ctx context.Context, p kernel.Principal, in search.Input) (search.Result[model.Workspace], error) {
	scope, err := s.workspaceScope(ctx, p)
	if err != nil {
		return search.Result[model.Workspace]{}, err
	}
	//nolint:wrapcheck // the store names the read; a refusal is answered as it is
	return s.store.SearchWorkspaces(ctx, p.AccountID, in, scope)
}

// SuggestWorkspaces lists the values of the name and stack of the
// workspaces of p's account's stacks in the spaces p may read, under in's
// predicates, so no value or count names a workspace p cannot read.
// Every field of Fields filters, but isLocked lists no values.
func (s *Service) SuggestWorkspaces(ctx context.Context, p kernel.Principal, in search.SuggestionsInput) (search.Suggestions, error) {
	scope, err := s.workspaceScope(ctx, p)
	if err != nil {
		return search.Suggestions{}, err
	}
	listed := []string{}
	for _, f := range suggested {
		if in.Fields == nil || slices.Contains(in.Fields, f) {
			listed = append(listed, f)
		}
	}
	in.Fields = listed
	return s.store.SuggestWorkspaces(ctx, p.AccountID, in, scope) //nolint:wrapcheck // as the store's
}

// workspaceScope is what p's workspace searches see: the spaces it may
// read and the stacks in them.
func (s *Service) workspaceScope(ctx context.Context, p kernel.Principal) (model.WorkspaceScope, error) {
	reach, err := s.authz.Reachable(ctx, p, accessapi.ActionSpaceRead)
	if err != nil {
		return model.WorkspaceScope{}, err //nolint:wrapcheck // the snapshot's read names itself
	}
	stacks, err := s.stacks.InSpaces(ctx, p.AccountID, reach)
	if err != nil {
		return model.WorkspaceScope{}, err //nolint:wrapcheck // the stacks domain names the read
	}
	return model.WorkspaceScope{Reachable: reach, Stacks: stacks}, nil
}

// SpaceOf is the space of the stack of acct's workspace raw, which the
// access domain decides an action on: accessapi.ErrNoSubject when acct
// lacks the workspace or its stack.
//
// ref: decision 0010 § "Storage"
func (s *Service) SpaceOf(ctx context.Context, acct kernel.AccountID, raw string) (kernel.ULID, error) {
	w, err := s.ByID(ctx, acct, raw)
	if errors.Is(err, ErrNotFound) {
		return kernel.ULID{}, accessapi.ErrNoSubject
	}
	if err != nil {
		return kernel.ULID{}, err
	}
	st, err := s.stacks.Get(ctx, acct, w.Stack)
	if errors.Is(err, stacksapi.ErrNotFound) {
		return kernel.ULID{}, accessapi.ErrNoSubject
	}
	return st.Space, err //nolint:wrapcheck // the stacks domain names the read
}

// ByID reads acct's workspace raw; ErrNotFound when raw is no
// workspace ID or acct lacks it.
func (s *Service) ByID(ctx context.Context, acct kernel.AccountID, raw string) (model.Workspace, error) {
	id, err := kernel.ParseULID(raw)
	if err != nil {
		return model.Workspace{}, fmt.Errorf("%w: %q", ErrNotFound, raw)
	}
	w, ok, err := s.store.WorkspaceByID(ctx, acct, id)
	switch {
	case err != nil:
		return model.Workspace{}, err //nolint:wrapcheck // the store names the read
	case !ok:
		return model.Workspace{}, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	return w, nil
}
