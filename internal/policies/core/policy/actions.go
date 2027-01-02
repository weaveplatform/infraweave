package policy

import (
	"context"
	"errors"
	"fmt"
	"slices"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/rego"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
)

// policyActions are the actions on a policy that exists, which creating one
// is not, in the catalogue's order.
var policyActions = []accessapi.Action{
	accessapi.ActionPolicySimulate, accessapi.ActionPolicyUpdate, accessapi.ActionPolicyDelete,
}

// granted reports whether held, the caller's actions in one space, let it
// perform action on a policy of kind there. A policy that attaches to
// stacks takes the action itself; a login, access, notification or intent
// policy reaches past the space it lives in, so only space administration
// will do.
func granted(held []accessapi.Action, kind rego.Type, action accessapi.Action) bool {
	return slices.Contains(held, accessapi.ActionSpaceAdmin) || attachable(kind) && slices.Contains(held, action)
}

// manage refuses p action on a policy of kind in space, naming the action
// that would allow it.
func (s *Service) manage(ctx context.Context, p kernel.Principal, kind rego.Type, action accessapi.Action, space kernel.ULID) error {
	held, err := s.deps.Authz.Actions(ctx, p, space)
	if err != nil {
		return fmt.Errorf("policies: authorize %s: %w", action, err)
	}
	if granted(held, kind, action) {
		return nil
	}
	if !attachable(kind) {
		action = accessapi.ActionSpaceAdmin
	}
	return &Denied{Action: action}
}

// placeLabels refuses p the automatic labels of after when they, or its move
// from the space before was in, could attach it to stacks p may not attach
// policies to. A grant in a space holds in every space below it, so the
// policy's own space answers for all it reaches, stacks not yet labelled
// included. before is the zero Policy for a new one.
func (s *Service) placeLabels(ctx context.Context, p kernel.Principal, before, after Policy) error {
	if !attachable(after.Type) {
		return nil
	}
	added := slices.ContainsFunc(after.Labels, func(label string) bool {
		names, all := automaticLabels([]string{label})
		return (all || len(names) > 0) && (before.Space != after.Space || !slices.Contains(before.Labels, label))
	})
	if !added {
		return nil
	}
	return s.manage(ctx, p, after.Type, accessapi.ActionStackPolicyAttach, after.Space)
}

// openEvidence refuses p the private evidence a policy of kind left in
// spaces: the inputs, sources and printed output its evaluations retain.
// The root space's administrator reads all of it. Anyone else needs
// POLICY_SIMULATE in every one of spaces, and reads stack policies' alone.
func (s *Service) openEvidence(ctx context.Context, p kernel.Principal, kind rego.Type, spaces ...kernel.ULID) error {
	err := s.require(ctx, p, p.AccountID.ULID)
	if _, refused := errors.AsType[*Denied](err); !refused {
		return err
	}
	if attachable(kind) {
		err = nil
		for _, space := range spaces {
			if err = s.manage(ctx, p, kind, accessapi.ActionPolicySimulate, space); err != nil {
				break
			}
		}
	}
	if denied, ok := errors.AsType[*Denied](err); ok {
		return &policyapi.SampleDenied{Action: string(denied.Action)}
	}
	return err
}

// Allowed lists, for each of rows, the policy actions p may perform on it,
// by the rules the operations enforce.
func (s *Service) Allowed(ctx context.Context, p kernel.Principal, rows ...Policy) (map[kernel.ULID][]accessapi.Action, error) {
	held := map[kernel.ULID][]accessapi.Action{}
	actions := func(space kernel.ULID) ([]accessapi.Action, error) {
		if got, ok := held[space]; ok {
			return got, nil
		}
		got, err := s.deps.Authz.Actions(ctx, p, space)
		if err != nil {
			return nil, fmt.Errorf("policies: allowed actions: %w", err)
		}
		held[space] = got
		return got, nil
	}
	root, err := actions(p.AccountID.ULID)
	if err != nil {
		return nil, err
	}
	out := make(map[kernel.ULID][]accessapi.Action, len(rows))
	for _, row := range rows {
		here, err := actions(row.Space)
		if err != nil {
			return nil, err
		}
		out[row.ID] = []accessapi.Action{}
		for _, action := range policyActions {
			judged := here
			if action == accessapi.ActionPolicySimulate && !attachable(row.Type) {
				judged = root
			}
			if granted(judged, row.Type, action) {
				out[row.ID] = append(out[row.ID], action)
			}
		}
	}
	return out, nil
}
